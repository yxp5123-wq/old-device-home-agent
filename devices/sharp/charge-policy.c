#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <linux/netlink.h>
#include <poll.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/ioctl.h>
#include <sys/reboot.h>
#include <sys/signalfd.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#ifndef CLOCK_BOOTTIME_ALARM
#define CLOCK_BOOTTIME_ALARM 9
#endif

#ifndef ROOT
#define ROOT "/data/sbm303sh-easytier"
#endif
#ifndef SUPPLY
#define SUPPLY "/sys/class/power_supply"
#endif
#define CAPACITY SUPPLY "/battery/capacity"
#define CHARGING SUPPLY "/battery_q/charging_enabled"
#define TEMPERATURE SUPPLY "/battery/batt_temp"
#define STATE ROOT "/charge-policy.state"
#define STOCK_CHARGING ROOT "/charge-policy.stock"
#define BYPASS_POLICY ROOT "/charge-policy.bypass"
#define BYPASS_STATE ROOT "/charge-policy.bypass.state"
#define BYPASS_ACTIVE ROOT "/charge-policy.bypass.active"
#define BYPASS_FAILED ROOT "/charge-policy.bypass.failed"
#define BATTERY_CURRENT SUPPLY "/battery/current_now"
#define THERMAL_STATE ROOT "/charge-policy.thermal"
#define THERMAL_HELPER ROOT "/thermal-alarm.sh"
#define LOG ROOT "/charge-policy.log"
#define LOCK ROOT "/charge-policy.lock"
#define WAKE_NAME "sharp_charge_policy"
#define WAKE_LOCK "/sys/power/wake_lock"
#define WAKE_UNLOCK "/sys/power/wake_unlock"
#define POLL_SECONDS 15
#define CHARGE_LIMIT 80
#define BYPASS_LOW 70
#define BYPASS_HIGH 80
#define USB_SETTLE_MS 5000
#define BYPASS_CONFIRM_MS 3000
#define BYPASS_VERIFY_MS 20000
#define BYPASS_FAULT_MS 10000
#define BYPASS_CURRENT_UA 20000
#define RESUME_VERIFY_MS 45000
#define CHARGING_CURRENT_UA 20000
#define STOP_TEMP 450
#define RESUME_TEMP 420
#define SHUTDOWN_TEMP 500

static int read_range(const char *path, int minimum, int maximum) {
    int fd = open(path, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return INT_MIN;
    char text[32];
    ssize_t n = read(fd, text, sizeof(text) - 1);
    close(fd);
    if (n <= 0) return INT_MIN;
    text[n] = '\0';
    char *end;
    errno = 0;
    long value = strtol(text, &end, 10);
    if (errno || end == text || value < minimum || value > maximum ||
        (*end != '\0' && (*end != '\n' || end[1] != '\0'))) return INT_MIN;
    return (int)value;
}

static int read_number(const char *path, int maximum) {
    int value = read_range(path, 0, maximum);
    return value == INT_MIN ? -1 : value;
}

static int write_control(const char *path, const char *value) {
    int fd = open(path, O_WRONLY | O_CLOEXEC);
    if (fd < 0) return -1;
    size_t length = strlen(value);
    ssize_t written = write(fd, value, length);
    int closed = close(fd);
    return written == (ssize_t)length && closed == 0 ? 0 : -1;
}

static int set_charging(int allowed) {
    return write_control(CHARGING, allowed ? "1\n" : "0\n") == 0 &&
        read_number(CHARGING, 1) == allowed ? 0 : -1;
}

static int save_state(const char *path, int allowed) {
    char pending[PATH_MAX];
    if (snprintf(pending, sizeof(pending), "%s.XXXXXX", path) >= (int)sizeof(pending))
        return -1;
    int fd = mkstemp(pending);
    if (fd < 0) return -1;
    ssize_t written = write(fd, allowed ? "1\n" : "0\n", 2);
    int synced = written == 2 ? fsync(fd) : -1;
    int closed = close(fd);
    if (written == 2 && synced == 0 && closed == 0 && rename(pending, path) == 0) return 0;
    unlink(pending);
    return -1;
}

static int target_for(int percent) {
    return percent < CHARGE_LIMIT;
}

static int charging_target(int thermal, int stock_charging, int actual,
                           int desired_soc, int owned_pause) {
    if (thermal != 0) return 0;
    if (!stock_charging) return desired_soc;
    return owned_pause ? 1 : actual;
}

static int pause_owned_after(int stock_charging, int actual, int desired,
                            int owned_pause) {
    return desired == 0 && (!stock_charging || owned_pause || actual != desired);
}

static int thermal_for(int temperature, int previous_hold) {
    if (temperature == INT_MIN) return -1;
    if (temperature >= SHUTDOWN_TEMP) return 2;
    return temperature >= STOP_TEMP || (previous_hold && temperature > RESUME_TEMP);
}

static int input_present(void) {
    return read_number(SUPPLY "/usb/present", 1) == 1 ||
        read_number(SUPPLY "/ac/online", 1) == 1 ||
        read_number(SUPPLY "/qpnp-dc/present", 1) == 1 ||
        read_number(SUPPLY "/wireless/online", 1) == 1;
}

static void report(const char *event, int percent, int allowed) {
    printf("%lld %s battery=%d charging_allowed=%d\n",
           (long long)time(NULL), event, percent, allowed);
    fflush(stdout);
}

static void report_temp(const char *event, int temperature) {
    printf("%lld %s battery_temp_decic=%d\n", (long long)time(NULL), event, temperature);
    fflush(stdout);
}

static void report_current(const char *event, int percent, int current) {
    printf("%lld %s battery=%d", (long long)time(NULL), event, percent);
    if (current == INT_MIN) printf(" current_ua=unavailable\n");
    else printf(" current_ua=%d\n", current);
    fflush(stdout);
}

/* Sharp SBM303SH S0030 shchg_type.h and shchg_kerl.c */
enum vendor_charge_mode { VENDOR_OFF, VENDOR_ON, VENDOR_POWER_FEED };
#define VENDOR_SET_SWITCH _IOW('s', 13, enum vendor_charge_mode)

struct bypass_state {
    int requested;
    int latched;
    int active;
    int recovery;
    int failed;
    int retry_used;
    int current_confirmed;
    int64_t usb_ready_at;
    int64_t verify_until;
    int64_t good_since;
    int64_t mismatch_since;
    int64_t resume_check_started;
    int resume_confirmed;
};

static int vendor_mode(enum vendor_charge_mode mode) {
    int fd = open("/dev/shchg", O_RDWR | O_CLOEXEC | O_NOFOLLOW);
    if (fd < 0) return -1;
    struct stat device;
    int rc = fstat(fd, &device);
    if (rc == 0) rc = S_ISCHR(device.st_mode) ? ioctl(fd, VENDOR_SET_SWITCH, &mode) : -1;
    close(fd);
    return rc;
}

static int bypass_target(int percent, int previous) {
    if (percent < 0) return previous;
    if (percent < BYPASS_LOW) return 0;
    if (percent >= BYPASS_HIGH) return 1;
    return previous;
}

static int usb_connected(void) {
    return read_number(SUPPLY "/usb/present", 1) == 1 &&
           read_number(SUPPLY "/usb/online", 1) == 1;
}

static void bypass_failure(struct bypass_state *state, const char *event, int percent) {
    if (!state->failed) {
        report(event, percent, -1);
        if (save_state(BYPASS_FAILED, 1)) report("bypass_failure_state_save_failed", percent, -1);
    }
    state->failed = 1;
}

static int restore_vendor_power(struct bypass_state *state, int thermal, int percent) {
    if (vendor_mode(thermal == 0 ? VENDOR_ON : VENDOR_OFF)) {
        bypass_failure(state, "bypass_restore_failed", percent);
        return -1;
    }
    state->active = 0;
    state->recovery = 0;
    state->current_confirmed = 0;
    state->good_since = 0;
    state->mismatch_since = 0;
    if (unlink(BYPASS_ACTIVE) && errno != ENOENT)
        bypass_failure(state, "bypass_recovery_marker_remove_failed", percent);
    report("bypass_released", percent, thermal == 0);
    return 0;
}

static int64_t monotonic_millis(void) {
    struct timespec now;
    if (clock_gettime(CLOCK_MONOTONIC, &now)) return -1;
    return (int64_t)now.tv_sec * 1000 + now.tv_nsec / 1000000;
}

static void retry_bypass(struct bypass_state *state, int percent, int thermal, int64_t now) {
    if (state->retry_used) bypass_failure(state, "bypass_retry_exhausted", percent);
    if (restore_vendor_power(state, thermal, percent) || state->failed) return;
    state->retry_used = 1;
    state->usb_ready_at = now + USB_SETTLE_MS;
    report("bypass_retry_scheduled", percent, 1);
}

static int bypass_current_ok(struct bypass_state *state, int percent, int64_t now) {
    int current = read_range(BATTERY_CURRENT, -10000000, 10000000);
    int near_zero = current >= -BYPASS_CURRENT_UA && current <= BYPASS_CURRENT_UA;
    if (near_zero) {
        state->mismatch_since = 0;
        if (!state->good_since) state->good_since = now;
        if (!state->current_confirmed && now - state->good_since >= BYPASS_CONFIRM_MS) {
            state->current_confirmed = 1;
            report_current("bypass_current_confirmed", percent, current);
        }
    } else {
        state->good_since = 0;
        if (!state->mismatch_since) state->mismatch_since = now;
    }
    if (state->current_confirmed) {
        if (!state->mismatch_since || now - state->mismatch_since < BYPASS_FAULT_MS) return 1;
    } else if (now < state->verify_until) return 1;

    const char *event = "bypass_battery_current_out_of_range";
    if (current == INT_MIN) event = "bypass_current_unavailable";
    else if (near_zero) event = "bypass_current_not_stable";
    report_current(event, percent, current);
    return 0;
}

static void check_recovered_charge(struct bypass_state *state, int eligible, int percent, int64_t now) {
    if (!eligible) {
        state->resume_check_started = 0;
        state->resume_confirmed = 0;
        return;
    }
    if (state->resume_confirmed) return;
    int current = read_range(BATTERY_CURRENT, -10000000, 10000000);
    if (current >= CHARGING_CURRENT_UA) {
        state->resume_confirmed = 1;
        report_current("bypass_recharge_confirmed", percent, current);
        return;
    }
    if (!state->resume_check_started) state->resume_check_started = now;
    else if (now - state->resume_check_started >= RESUME_VERIFY_MS) {
        report_current("bypass_recharge_current", percent, current);
        bypass_failure(state, "bypass_recharge_not_confirmed", percent);
    }
}

static void update_bypass(struct bypass_state *state, int percent, int thermal, int allowed,
                          int64_t now, int usb_detached) {
    if (!state->requested && !state->active) return;
    if (now < 0) bypass_failure(state, "bypass_clock_unavailable", percent);
    int usb = usb_connected() && !usb_detached;
    if (!usb) {
        state->usb_ready_at = 0;
        state->retry_used = 0;
    } else if (!state->usb_ready_at) {
        state->usb_ready_at = now + USB_SETTLE_MS;
    }
    int chosen = bypass_target(percent, state->latched);
    if (state->requested && percent >= 0 && chosen != state->latched && (usb || chosen == 0)) {
        if (save_state(BYPASS_STATE, chosen)) bypass_failure(state, "bypass_state_save_failed", percent);
        else state->latched = chosen;
    }
    int eligible = state->requested && !state->failed && state->latched &&
        usb && thermal == 0 && percent >= 0 && allowed == 1;
    if (state->active) {
        if (!eligible || state->recovery) restore_vendor_power(state, thermal, percent);
        else if (!bypass_current_ok(state, percent, now)) retry_bypass(state, percent, thermal, now);
        return;
    }
    check_recovered_charge(state, state->requested && !state->failed && usb &&
                           thermal == 0 && allowed == 1 && percent >= 0 && percent < BYPASS_LOW,
                           percent, now);
    if (!eligible || now < state->usb_ready_at) return;
    if (save_state(BYPASS_ACTIVE, 1)) {
        bypass_failure(state, "bypass_entry_preparation_failed", percent);
        return;
    }
    state->active = 1;
    state->verify_until = now + BYPASS_VERIFY_MS;
    if (vendor_mode(VENDOR_POWER_FEED)) {
        report("bypass_switch_failed", percent, -1);
        retry_bypass(state, percent, thermal, now);
    } else {
        report("bypass_entered", percent, 0);
    }
}

static int thermal_action(const char *action, int retries) {
    pid_t pid = fork();
    if (pid < 0) return -1;
    if (!pid) {
        sigset_t unblocked;
        sigemptyset(&unblocked);
        sigprocmask(SIG_SETMASK, &unblocked, NULL);
        if (strcmp(action, "fallback-poweroff") == 0) {
            sync();
            reboot(RB_POWER_OFF);
        } else {
            execl(THERMAL_HELPER, THERMAL_HELPER, action, (char *)NULL);
        }
        _exit(127);
    }
    int status;
    for (int i = 0; i < retries; ++i) {
        pid_t done = waitpid(pid, &status, WNOHANG);
        if (done == pid) return WIFEXITED(status) && WEXITSTATUS(status) == 0 ? 0 : -1;
        if (done < 0 && errno != EINTR) return -1;
        poll(NULL, 0, 100);
    }
    kill(pid, SIGKILL);
    while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {}
    return -1;
}

static int power_events(void) {
    int fd = socket(AF_NETLINK, SOCK_DGRAM | SOCK_CLOEXEC | SOCK_NONBLOCK,
                    NETLINK_KOBJECT_UEVENT);
    if (fd < 0) return -1;
    struct sockaddr_nl address = {.nl_family = AF_NETLINK, .nl_groups = 1};
    if (bind(fd, (struct sockaddr *)&address, sizeof(address))) {
        close(fd);
        return -1;
    }
    return fd;
}

static int read_power_event(int fd, int *usb_detached) {
    char message[4096];
    struct sockaddr_nl origin;
    socklen_t size = sizeof(origin);
    ssize_t n = recvfrom(fd, message, sizeof(message), 0,
                         (struct sockaddr *)&origin, &size);
    if (n <= 0 || origin.nl_pid != 0) return 0;
    int power = 0, usb = 0, offline = 0;
    for (size_t offset = 0; offset < (size_t)n;) {
        size_t length = strnlen(message + offset, (size_t)n - offset);
        if (length == (size_t)n - offset) break;
        const char *field = message + offset;
        if (!strcmp(field, "SUBSYSTEM=power_supply")) power = 1;
        else if (!strcmp(field, "POWER_SUPPLY_NAME=usb")) usb = 1;
        else if (!strcmp(field, "POWER_SUPPLY_PRESENT=0") ||
                 !strcmp(field, "POWER_SUPPLY_ONLINE=0")) offline = 1;
        offset += length + 1;
    }
    *usb_detached = power && usb && offline;
    return power;
}

static int detach(void) {
    int log = open(LOG, O_WRONLY | O_APPEND | O_CREAT | O_CLOEXEC | O_NOFOLLOW, 0600);
    int input = open("/dev/null", O_RDONLY | O_CLOEXEC);
    if (log < 0 || input < 0) return -1;
    pid_t pid = fork();
    if (pid < 0) return -1;
    if (pid > 0) {
        printf("charge_policy_pid=%ld\n", (long)pid);
        _exit(fflush(stdout) ? 1 : 0);
    }
    if (setsid() < 0 || dup2(input, STDIN_FILENO) < 0 || dup2(log, STDOUT_FILENO) < 0 ||
        dup2(log, STDERR_FILENO) < 0) return -1;
    close(input);
    close(log);
    return 0;
}

int main(int argc, char **argv) {
    if (getuid() != 0 || argc > 2 || (argc == 2 && strcmp(argv[1], "--daemon"))) return 2;
    umask(0077);
    int lock = open(LOCK, O_WRONLY | O_CREAT | O_CLOEXEC | O_NOFOLLOW, 0600);
    if (lock < 0) return 1;
    if (flock(lock, LOCK_EX | LOCK_NB)) {
        if (errno == EWOULDBLOCK) return 0;
        return 1;
    }
    if (argc == 2 && detach()) return 1;

    sigset_t signals;
    sigemptyset(&signals);
    sigaddset(&signals, SIGTERM);
    sigaddset(&signals, SIGINT);
    sigaddset(&signals, SIGALRM);
    if (sigprocmask(SIG_BLOCK, &signals, NULL)) return 1;
    int signal_fd = signalfd(-1, &signals, SFD_CLOEXEC);
    if (signal_fd < 0) return 1;
    int event_fd = power_events();
    timer_t alarm;
    struct sigevent alarm_event = {.sigev_notify = SIGEV_SIGNAL, .sigev_signo = SIGALRM};
    int alarm_ready = timer_create(CLOCK_BOOTTIME_ALARM, &alarm_event, &alarm) == 0;
    int stock_charging = access(STOCK_CHARGING, F_OK) == 0;
    struct bypass_state bypass = {
        .requested = access(BYPASS_POLICY, F_OK) == 0,
        .latched = read_number(BYPASS_STATE, 1) == 1,
        .active = access(BYPASS_ACTIVE, F_OK) == 0,
        .failed = access(BYPASS_FAILED, F_OK) == 0,
    };
    bypass.recovery = bypass.active;
    if (bypass.requested || bypass.active) stock_charging = 1;
    printf("charge policy started mode=%s low=%d high=%d pause_temp_decic=%d shutdown_temp_decic=%d wake_alarm=%d power_events=%d usb_settle_ms=%d bypass_current_ua=%d\n",
           bypass.requested ? "power-feed" : (stock_charging ? "stock-with-thermal-protection" : "soc-limit"),
           bypass.requested ? BYPASS_LOW : CHARGE_LIMIT,
           bypass.requested ? BYPASS_HIGH : CHARGE_LIMIT,
           STOP_TEMP, SHUTDOWN_TEMP, alarm_ready, event_fd >= 0, USB_SETTLE_MS, BYPASS_CURRENT_UA);
    fflush(stdout);
    int saved = read_number(STATE, 1);
    int previous = saved;
    int owned_pause = saved == 0;
    int saved_heat = read_number(THERMAL_STATE, 1);
    int heat_hold = saved_heat == 1;
    int last_thermal = 0;
    int shutdown_started = 0;
    int previous_error = 0;
    int first = 1;
    int has_wake_lock = 0;
    int wake_lock_failed = 0;
    int usb_detached = 0;
    time_t wake_refreshed = 0;
    struct pollfd fds[] = {{.fd = signal_fd, .events = POLLIN},
                           {.fd = event_fd, .events = POLLIN}};

    for (;;) {
        int percent = read_number(CAPACITY, 100);
        int actual = read_number(CHARGING, 1);
        int temperature = read_range(TEMPERATURE, -400, 1250);
        int thermal = thermal_for(temperature, heat_hold);
        if (thermal >= 0) heat_hold = thermal != 0;
        if (thermal == -1 && (first || last_thermal != -1))
            report_temp("temperature_unavailable_charging_blocked", -999);

        int soc_known = percent >= 0;
        int desired_soc = previous < 0 ? actual : previous;
        if (soc_known) desired_soc = target_for(percent);
        int desired = charging_target(thermal, stock_charging, actual, desired_soc, owned_pause);
        update_bypass(&bypass, percent, thermal, owned_pause ? 0 : actual,
                      monotonic_millis(), usb_detached);
        int quick_poll = bypass.active || usb_detached ||
            (bypass.requested && !bypass.failed && bypass.latched && bypass.usb_ready_at &&
             thermal == 0 && actual == 1);
        usb_detached = 0;
        if (desired < 0 || (thermal == 0 && ((!stock_charging && !soc_known) || actual < 0))) {
            if (!previous_error) report("read_failed", percent, actual);
            previous_error = 1;
        } else if ((desired != actual && set_charging(desired)) ||
                   (bypass.requested && thermal == 0 && owned_pause && desired == 1 &&
                    vendor_mode(VENDOR_ON))) {
            if (!previous_error) report("switch_failed", percent, desired);
            previous_error = 1;
        } else {
            owned_pause = pause_owned_after(stock_charging, actual, desired, owned_pause);
            if (desired != actual || first || previous_error)
                report(desired ? "charging_allowed" : "charging_paused", percent, desired);
            previous_error = 0;
            first = 0;
            int state = stock_charging ? !owned_pause : (soc_known ? desired_soc : -1);
            if (state >= 0) {
                previous = state;
                if (state != saved) {
                    if (save_state(STATE, state)) report("state_save_failed", percent, state);
                    else saved = state;
                }
            }
        }
        if (thermal >= 0 && heat_hold != saved_heat) {
            if (save_state(THERMAL_STATE, heat_hold)) report_temp("thermal_state_save_failed", temperature);
            else saved_heat = heat_hold;
        }
        if (thermal > 0 && last_thermal != thermal) {
            report_temp(thermal == 2 ? "thermal_shutdown_threshold" : "thermal_charge_pause", temperature);
            if (thermal_action("alarm", 30)) report_temp("thermal_alarm_failed", temperature);
        } else if (thermal == 0 && last_thermal > 0) {
            report_temp("thermal_recovered", temperature);
        }
        last_thermal = thermal;
        if (thermal == 2 && !shutdown_started) {
            if (thermal_action("shutdown", 30) == 0) {
                shutdown_started = 1;
                report_temp("thermal_shutdown_requested", temperature);
            } else {
                report_temp("android_shutdown_failed", temperature);
                if (thermal_action("fallback-poweroff", 20) == 0) shutdown_started = 1;
            }
        }
        int plugged = input_present();
        if (alarm_ready) {
            struct itimerspec next = {.it_value = {.tv_sec = plugged ? POLL_SECONDS : 0}};
            if (timer_settime(alarm, 0, &next, NULL)) {
                report("wake_alarm_failed", percent, actual);
                timer_delete(alarm);
                alarm_ready = 0;
            }
        }
        if (!alarm_ready && plugged) {
            struct timespec now;
            if (clock_gettime(CLOCK_MONOTONIC, &now) == 0 &&
                (!has_wake_lock || now.tv_sec - wake_refreshed >= POLL_SECONDS)) {
                if (write_control(WAKE_LOCK, WAKE_NAME " 45000000000\n")) {
                    if (!wake_lock_failed) report("plugged_wake_lock_failed", percent, actual);
                    wake_lock_failed = 1;
                } else {
                    if (!has_wake_lock || wake_lock_failed)
                        report("plugged_wake_lock_active", percent, actual);
                    has_wake_lock = 1;
                    wake_lock_failed = 0;
                    wake_refreshed = now.tv_sec;
                }
            }
        } else if (has_wake_lock && write_control(WAKE_UNLOCK, WAKE_NAME "\n") == 0) {
            has_wake_lock = 0;
        }
        for (;;) {
            int ready = poll(fds, 2, (quick_poll ? 1 : POLL_SECONDS) * 1000);
            if (ready <= 0) break;
            if (fds[0].revents & POLLIN) {
                struct signalfd_siginfo info;
                if (read(signal_fd, &info, sizeof(info)) != sizeof(info)) return 1;
                if (info.ssi_signo == SIGTERM || info.ssi_signo == SIGINT) goto stop;
                break;
            }
            if (fds[1].revents & POLLIN) {
                if (read_power_event(event_fd, &usb_detached)) break;
            } else if (fds[1].revents & (POLLERR | POLLHUP | POLLNVAL)) {
                close(event_fd);
                fds[1].fd = -1;
            }
        }
    }

stop:
    if (alarm_ready) timer_delete(alarm);
    if (has_wake_lock) write_control(WAKE_UNLOCK, WAKE_NAME "\n");
    int temperature = read_range(TEMPERATURE, -400, 1250);
    if (bypass.active && restore_vendor_power(&bypass, thermal_for(temperature, heat_hold), -1))
        return 1;
    if (owned_pause && thermal_for(temperature, heat_hold) == 0 && set_charging(1)) {
        report("restore_failed", -1, 1);
        return 1;
    }
    unlink(STATE);
    report("stopped", -1, read_number(CHARGING, 1));
    return 0;
}
