#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/serial.h>
#include <poll.h>
#include <sched.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <sys/un.h>
#include <termios.h>
#include <time.h>
#include <unistd.h>

static volatile sig_atomic_t interrupted;

static void stop_probe(int signal_number) {
    interrupted = signal_number;
}

static int same_terminal(const struct termios *a, const struct termios *b) {
    return a->c_iflag == b->c_iflag && a->c_oflag == b->c_oflag &&
        a->c_cflag == b->c_cflag && a->c_lflag == b->c_lflag &&
        cfgetispeed(a) == cfgetispeed(b) && cfgetospeed(a) == cfgetospeed(b) &&
        memcmp(a->c_cc, b->c_cc, NCCS) == 0;
}

static int shutdown_pin(void) {
    FILE *gpio = fopen("/sys/kernel/debug/gpio", "r");
    if (!gpio) return -1;
    char line[512];
    int value = -1;
    while (fgets(line, sizeof(line), gpio)) {
        if (!strstr(line, "IRDA_SD")) continue;
        if (strstr(line, "out hi")) value = 1;
        if (strstr(line, "out lo")) value = 0;
        break;
    }
    fclose(gpio);
    return value;
}


static int64_t monotonic_ns(void) {
    struct timespec timestamp;
    clock_gettime(CLOCK_MONOTONIC, &timestamp);
    return (int64_t)timestamp.tv_sec * 1000000000 + timestamp.tv_nsec;
}

static int wait_for_mark(int64_t deadline) {
    const int64_t spin_ns = 500000;
    int64_t now = monotonic_ns();
    if (deadline - now > spin_ns) {
        const int64_t wake = deadline - spin_ns;
        struct timespec target = {wake / 1000000000, wake % 1000000000};
        int result = clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &target, NULL);
        if (result != 0) {
            errno = result;
            return -1;
        }
    }
    while (monotonic_ns() < deadline && !interrupted) {}
    if (interrupted) {
        errno = EINTR;
        return -1;
    }
    return 0;
}

static long mark_interval_us(uint16_t code, unsigned int mark) {
    if (mark == 0) return 6000;
    if (mark <= 16) return ((code >> (16 - mark)) & 1) ? 3000 : 2000;
    if (mark == 17) return 4500;
    return 23500;
}

static int send_key(int port, uint16_t code) {
    const unsigned int required_frames = 3;
    const unsigned int attempt_limit = 5;
    const int64_t maximum_late_ns = 380000;
    const int64_t restart_gap_ns = 26000000;
    const uint8_t carrier_bytes[11] = {0};
    struct serial_icounter_struct before, after;
    if (ioctl(port, TIOCGICOUNT, &before)) return -1;

    const int previous_policy = (int)syscall(SYS_sched_getscheduler, 0);
    struct sched_param previous_priority;
    const struct sched_param pulse_priority = {.sched_priority = 1};
    if (previous_policy < 0 || syscall(SYS_sched_getparam, 0, &previous_priority) < 0 ||
        syscall(SYS_sched_setscheduler, 0, SCHED_FIFO, &pulse_priority) < 0) {
        perror("prepare IR pulse scheduling");
        return -1;
    }

    int saved_error = 0;
    unsigned int complete_frames = 0, skipped_frames = 0, bytes_written = 0;
    int64_t worst_frame_ns = 0;
    int64_t deadline = monotonic_ns() + 1000000;
    for (unsigned int attempt = 0;
         complete_frames < required_frames && attempt < attempt_limit && !saved_error;
         ++attempt) {
        int64_t worst_mark_ns = 0;
        for (unsigned int mark = 0; mark < 19; ++mark) {
            if (wait_for_mark(deadline)) {
                saved_error = errno;
                break;
            }
            worst_mark_ns = monotonic_ns() - deadline;
            if (worst_mark_ns > maximum_late_ns) break;

            size_t count = mark == 0 ? sizeof(carrier_bytes) : 2;
            ssize_t sent = write(port, carrier_bytes, count);
            if (sent != (ssize_t)count) {
                saved_error = sent < 0 ? errno : EIO;
                break;
            }
            bytes_written += (unsigned int)sent;
            worst_mark_ns = monotonic_ns() - deadline;
            if (worst_mark_ns > maximum_late_ns) break;

            if (worst_mark_ns > worst_frame_ns) worst_frame_ns = worst_mark_ns;
            deadline += mark_interval_us(code, mark) * 1000LL;
        }
        if (saved_error) break;
        if (worst_mark_ns <= maximum_late_ns) {
            ++complete_frames;
        } else {
            // Give the receiver a quiet interval before starting a fresh frame.
            ++skipped_frames;
            deadline = monotonic_ns() + restart_gap_ns;
        }
    }
    if (syscall(SYS_sched_setscheduler, 0, previous_policy, &previous_priority) < 0) {
        perror("restore normal scheduling");
        interrupted = SIGTERM;
        return -1;
    }
    if (saved_error) {
        errno = saved_error;
        return -1;
    }
    if (tcdrain(port)) return -1;
    int pending;
    if (ioctl(port, TIOCOUTQ, &pending) || ioctl(port, TIOCGICOUNT, &after)) return -1;
    printf("TX code=0x%04x frames=%u skipped=%u bytes=%u uart_tx_delta=%d tx_queue=%d max_dispatch_late_us=%.1f\n",
        (unsigned int)code, complete_frames, skipped_frames, bytes_written, after.tx - before.tx,
        pending, worst_frame_ns / 1000.0);
    if (pending != 0 || after.tx - before.tx != (int)bytes_written) {
        errno = EIO;
        return -1;
    }
    if (complete_frames < required_frames) {
        errno = ETIMEDOUT;
        return -1;
    }
    return 0;
}

static int transmit(unsigned char function, int validate_only) {
    int port = -1, power = -1, configured = 0, result = 1;
    struct termios previous = {0}, current, restored = {0};
    struct stat info;

    if (shutdown_pin() != 1) {
        fputs("unexpected initial IRDA shutdown pin state\n", stderr);
        goto done;
    }
    port = open("/dev/ttyHSL3", O_RDWR | O_NONBLOCK | O_NOCTTY | O_CLOEXEC | O_NOFOLLOW);
    if (port < 0 || fstat(port, &info) || !S_ISCHR(info.st_mode)) {
        perror("open infrared UART");
        goto done;
    }
    int discipline;
    if (ioctl(port, TIOCGETD, &discipline) || tcgetattr(port, &previous)) {
        perror("read infrared UART settings");
        goto done;
    }
    if (discipline != 0) {
        fprintf(stderr, "UART has unexpected line discipline %d\n", discipline);
        goto done;
    }
    if (ioctl(port, TIOCEXCL)) {
        perror("lock infrared UART");
        goto done;
    }
    current = previous;
    cfmakeraw(&current);
    current.c_cflag &= ~(CSIZE | CSTOPB | PARENB | CRTSCTS);
    current.c_cflag |= CS8 | CREAD | CLOCAL;
    if (cfsetispeed(&current, B38400) || cfsetospeed(&current, B38400)) {
        perror("prepare 38400 baud");
        goto done;
    }
    configured = 1;
    if (tcsetattr(port, TCSANOW, &current) || tcgetattr(port, &restored) ||
        cfgetospeed(&restored) != B38400 ||
        (restored.c_cflag & (CSIZE | CSTOPB | PARENB | CRTSCTS)) != CS8) {
        perror("apply or read back 38400 8N1");
        goto done;
    }
    power = open("/dev/msm_shirda", O_RDONLY | O_CLOEXEC | O_NOFOLLOW);
    if (power < 0) {
        perror("enable IrDA transceiver");
        goto done;
    }
    if (shutdown_pin() != 0) {
        fputs("IRDA transceiver did not leave shutdown\n", stderr);
        goto done;
    }
    if (!validate_only && send_key(port, 0x0200u | function)) {
        perror("send Konka key");
        goto done;
    }
    result = 0;
done:
    if (power >= 0) {
        if (close(power)) {
            perror("close IrDA transceiver");
            result = 1;
        } else {
            if (shutdown_pin() != 1) {
                fputs("IRDA shutdown pin not restored\n", stderr);
                result = 1;
            }
        }
    }
    if (configured) {
        memset(&restored, 0, sizeof(restored));
        if (tcsetattr(port, TCSANOW, &previous) || tcgetattr(port, &restored) ||
            !same_terminal(&previous, &restored)) {
            fputs("UART_RESTORE_MISMATCH\n", stderr);
            result = 1;
        }
    }
    if (port >= 0) close(port);
    return interrupted ? 1 : result;
}


static const char app_data[] = "/data/data/cn.local.sharpremote";
static const char socket_name[] = "zsk.sharp.remote.v1";

static int permitted(int client) {
    struct ucred peer;
    struct stat app;
    socklen_t length = sizeof(peer);
    return getsockopt(client, SOL_SOCKET, SO_PEERCRED, &peer, &length) == 0 &&
        stat(app_data, &app) == 0 && S_ISDIR(app.st_mode) &&
        app.st_uid >= 10000 && app.st_uid == peer.uid;
}

static int valid_function(unsigned char function) {
    // The user-facing keys in the LED70U5 firmware's Konka table.
    if (function <= 9) return 1;
    switch (function) {
        case 0x0a: case 0x0b: case 0x0d:
        case 0x10: case 0x11: case 0x12: case 0x13: case 0x14: case 0x15:
        case 0x1c: case 0x1d: case 0x1e:
        case 0x24: case 0x25: case 0x27: case 0x2a:
        case 0x2b: case 0x2c: case 0x2d: case 0x2e: case 0x2f:
        case 0x30: case 0x31: case 0x38:
            return 1;
        default:
            return 0;
    }
}

static void receive_command(int client, int validate_only) {
    if (!permitted(client)) return;
    struct pollfd waiting = {.fd = client, .events = POLLIN};
    if (poll(&waiting, 1, 500) <= 0 || !(waiting.revents & POLLIN)) return;
    unsigned char function;
    if (recv(client, &function, 1, 0) != 1) return;

    unsigned char reply = 0;
    if (function == 0xff) {
        reply = shutdown_pin() == 1 && access("/dev/ttyHSL3", R_OK | W_OK) == 0 &&
            access("/dev/msm_shirda", R_OK) == 0;
    } else if (valid_function(function) && transmit(function, validate_only) == 0) {
        reply = validate_only ? 2 : 1;
        printf("KEY 0x02%02X %s\n", (unsigned int)function,
            validate_only ? "validated without emission" : "sent");
    } else {
        fprintf(stderr, "KEY 0x02%02X failed\n", (unsigned int)function);
    }
    send(client, &reply, 1, MSG_NOSIGNAL);
}

int main(void) {
#ifdef VERIFY_WITHOUT_EMISSION
    const int validate_only = 1;
#else
    const int validate_only = 0;
#endif
    if (geteuid() != 0) return 1;
    setvbuf(stdout, NULL, _IOLBF, 0);
    struct sigaction signals = {.sa_handler = stop_probe};
    sigemptyset(&signals.sa_mask);
    if (sigaction(SIGHUP, &signals, NULL) || sigaction(SIGINT, &signals, NULL) ||
        sigaction(SIGTERM, &signals, NULL)) return 1;

    int listener = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (listener < 0) {
        perror("create IR socket");
        return 1;
    }
    struct sockaddr_un address = {.sun_family = AF_UNIX};
    memcpy(address.sun_path + 1, socket_name, sizeof(socket_name) - 1);
    socklen_t length = (socklen_t)(__builtin_offsetof(struct sockaddr_un, sun_path) + sizeof(socket_name));
    if (bind(listener, (struct sockaddr *)&address, length) || listen(listener, 4)) {
        perror("listen for local IR commands");
        close(listener);
        return 1;
    }

    printf("SHARP_REMOTE_READY mode=%s\n", validate_only ? "validation" : "normal");
    while (!interrupted) {
        int client = accept(listener, NULL, NULL);
        if (client < 0) {
            if (errno == EINTR) continue;
            perror("accept local IR command");
            close(listener);
            return 1;
        }
        receive_command(client, validate_only);
        close(client);
    }
    close(listener);
    return 0;
}
