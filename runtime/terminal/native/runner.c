#define _GNU_SOURCE
#include <arpa/inet.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <poll.h>
#include <sched.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/mount.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <sys/time.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#define BASE "/data/zsk-smart-speaker/terminal"
#define WORKSPACE "/data/zsk-smart-speaker/main/.picoclaw/workspace/terminal"
#define JAIL BASE "/jail"
#define GROUP BASE "/freezer/job"
#define ENDPOINT BASE "/run/shell.sock"
#define BROKER_UID 19998
#define JOB_UID 19997
#define WORKSPACE_GID 9999
#define MAX_COMMAND 8192
#define MAX_OUTPUT 32768
#define WALL_SECONDS 10

static volatile sig_atomic_t stopping;

static void stop_requested(int signal_number) {
    (void)signal_number;
    stopping = 1;
}

static void fail(const char *step) {
    perror(step);
    exit(1);
}

static int write_all(int fd, const void *data, size_t len) {
    const unsigned char *ptr = data;
    while (len) {
        ssize_t n = write(fd, ptr, len);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        ptr += n;
        len -= (size_t)n;
    }
    return 0;
}

static int read_all(int fd, void *data, size_t len) {
    unsigned char *ptr = data;
    while (len) {
        ssize_t n = read(fd, ptr, len);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        ptr += n;
        len -= (size_t)n;
    }
    return 0;
}

static int control(const char *path, const char *value) {
    int fd = open(path, O_WRONLY | O_CLOEXEC | O_NOFOLLOW);
    if (fd < 0) return -1;
    int result = write_all(fd, value, strlen(value));
    close(fd);
    return result;
}

static long long milliseconds(void) {
    struct timespec t;
    if (clock_gettime(CLOCK_MONOTONIC, &t) != 0) fail("monotonic clock");
    return (long long)t.tv_sec * 1000 + t.tv_nsec / 1000000;
}

static int wait_frozen(void) {
    for (int i = 0; i < 60; i++) {
        int fd = open(GROUP "/freezer.state", O_RDONLY | O_CLOEXEC);
        if (fd < 0) return -1;
        char state[32];
        ssize_t n = read(fd, state, sizeof(state));
        close(fd);
        if (n >= 6 && !memcmp(state, "FROZEN", 6)) return 0;
        usleep(20000);
    }
    return -1;
}

static int reap_group(void) {
    if (control(GROUP "/freezer.state", "FROZEN") || wait_frozen()) {
        control(GROUP "/freezer.state", "THAWED");
        return -1;
    }
    FILE *tasks = fopen(GROUP "/tasks", "r");
    int result = 0;
    if (tasks == NULL) result = -1;
    else {
        long id;
        while (fscanf(tasks, "%ld", &id) == 1) {
            if (id < 2 || id > INT32_MAX) { result = -1; break; }
            if (kill((pid_t)id, SIGKILL) && errno != ESRCH) result = -1;
        }
        if (ferror(tasks)) result = -1;
        fclose(tasks);
    }
    if (control(GROUP "/freezer.state", "THAWED")) return -1;
    return result;
}

static int set_limit(int resource, rlim_t size) {
    struct rlimit limit = {size, size};
    return setrlimit(resource, &limit);
}

static void exec_in_jail(const char *script, int start, int output, int null_fd, pid_t supervisor) {
    if (prctl(PR_SET_PDEATHSIG, SIGKILL) || getppid() != supervisor) _exit(125);
    unsigned char authorized;
    if (read_all(start, &authorized, 1) || authorized != 1) _exit(125);
    if (dup2(null_fd, STDIN_FILENO) < 0 || dup2(output, STDOUT_FILENO) < 0 ||
        dup2(output, STDERR_FILENO) < 0) _exit(125);
    close(start);
    close(output);
    if (null_fd > 2) close(null_fd);

    gid_t supplemental = WORKSPACE_GID;
    if (chroot(JAIL) || chdir("/work") || setgroups(1, &supplemental) ||
        setgid(JOB_UID) || setuid(JOB_UID) || getuid() != JOB_UID ||
        getgid() != JOB_UID || prctl(PR_SET_PDEATHSIG, SIGKILL) ||
        getppid() != supervisor) _exit(125);
    umask(0002);
    if (set_limit(RLIMIT_CORE, 0) || set_limit(RLIMIT_CPU, 6) ||
        set_limit(RLIMIT_AS, 128UL << 20) || set_limit(RLIMIT_NPROC, 12) ||
        set_limit(RLIMIT_NOFILE, 64) || set_limit(RLIMIT_FSIZE, 4UL << 20)) _exit(125);
    char *const argv[] = {"/bin/sh", "-c", (char *)script, NULL};
    char *const env[] = {"PATH=/bin", "HOME=/work", "LANG=C", "LC_ALL=C", NULL};
    execve(argv[0], argv, env);
    _exit(125);
}

static int group_empty(void) {
    int fd = open(GROUP "/tasks", O_RDONLY | O_CLOEXEC);
    if (fd < 0) return 0;
    char byte;
    ssize_t n = read(fd, &byte, 1);
    close(fd);
    return n == 0;
}

/* Pico's file tool makes 0600 files. Share its files only inside the dedicated
 * terminal tree. Descriptor-relative opens reject symlinks and anchored stats
 * skip hard links and files outside this filesystem. */
static int share_directory(int fd, dev_t device, unsigned depth, unsigned *remaining) {
    if (depth > 12) { close(fd); return -1; }
    DIR *dir = fdopendir(fd);
    if (dir == NULL) {
        close(fd);
        return -1;
    }
    struct dirent *entry;
    int result = 0;
    for (;;) {
        errno = 0;
        entry = readdir(dir);
        if (entry == NULL) {
            if (errno) result = -1;
            break;
        }
        if (!strcmp(entry->d_name, ".") || !strcmp(entry->d_name, "..")) continue;
        if (*remaining == 0) { result = -1; break; }
        (*remaining)--;
        struct stat found;
        if (fstatat(dirfd(dir), entry->d_name, &found, AT_SYMLINK_NOFOLLOW) ||
            found.st_dev != device || found.st_gid != WORKSPACE_GID) continue;
        int directory = S_ISDIR(found.st_mode);
        if (!directory && (!S_ISREG(found.st_mode) || found.st_uid != WORKSPACE_GID ||
            found.st_nlink != 1 || (found.st_mode & 0060) == 0060)) continue;
        int flags = O_RDONLY | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC;
        int handle = openat(dirfd(dir), entry->d_name, flags | (directory ? O_DIRECTORY : 0));
        if (handle < 0) continue;
        struct stat opened;
        if (fstat(handle, &opened) || opened.st_dev != device ||
            opened.st_ino != found.st_ino || opened.st_gid != WORKSPACE_GID ||
            (directory ? !S_ISDIR(opened.st_mode) : !S_ISREG(opened.st_mode))) {
            close(handle);
            continue;
        }
        if (opened.st_uid == WORKSPACE_GID && (directory || opened.st_nlink == 1)) {
            mode_t permission = opened.st_mode & 07777;
            mode_t share = (permission & 0700) >> 3;
            if (directory) share |= S_ISGID;
            else share &= 0060;
            if ((permission | share) != permission && fchmod(handle, permission | share)) {
                close(handle);
                result = -1;
                break;
            }
        }
        if (directory) {
            if (share_directory(handle, device, depth + 1, remaining)) {
                result = -1;
                break;
            }
        } else close(handle);
    }
    closedir(dir);
    return result;
}

static int share_workspace(void) {
    int dir = open(JAIL "/work", O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (dir < 0) return -1;
    struct stat st;
    if (fstat(dir, &st)) { close(dir); return -1; }
    unsigned remaining = 4096;
    return share_directory(dir, st.st_dev, 0, &remaining);
}

static int run_job(const char *script, char *data, uint32_t *used, uint32_t *truncated) {
    if (share_workspace()) return 125;
    int start[2], output[2];
    if (pipe2(start, O_CLOEXEC)) return 125;
    if (pipe2(output, O_CLOEXEC)) {
        close(start[0]); close(start[1]);
        return 125;
    }
    int null_fd = open("/dev/null", O_RDONLY | O_CLOEXEC);
    if (null_fd < 0) {
        close(start[0]); close(start[1]); close(output[0]); close(output[1]);
        return 125;
    }
    pid_t supervisor = getpid();
    pid_t child = fork();
    if (child == 0) {
        close(start[1]); close(output[0]);
        exec_in_jail(script, start[0], output[1], null_fd, supervisor);
    }
    close(start[0]); close(output[1]); close(null_fd);
    if (child < 0) { close(start[1]); close(output[0]); return 125; }

    char pid[32];
    snprintf(pid, sizeof(pid), "%ld", (long)child);
    const unsigned char allow = 1;
    int admitted = control(GROUP "/tasks", pid) == 0 && write_all(start[1], &allow, 1) == 0;
    close(start[1]);
    if (!admitted) kill(child, SIGKILL);
    int status = 0, exited = 0, timed_out = 0, fdopen = 1;
    long long limit = milliseconds() + WALL_SECONDS * 1000;
    while (admitted && !exited && !stopping) {
        if (waitpid(child, &status, WNOHANG) == child) { exited = 1; break; }
        if (milliseconds() >= limit) { timed_out = 1; break; }
        struct pollfd fd = {.fd = fdopen ? output[0] : -1, .events = POLLIN};
        int ready = poll(&fd, 1, 50);
        if (ready <= 0) continue;
        char block[4096];
        ssize_t n = read(output[0], block, sizeof(block));
        if (n <= 0) { fdopen = 0; continue; }
        uint32_t copy = (uint32_t)n > MAX_OUTPUT - *used ? MAX_OUTPUT - *used : (uint32_t)n;
        memcpy(data + *used, block, copy);
        *used += copy;
        if (copy < (uint32_t)n) *truncated = 1;
    }
    if (reap_group()) stopping = 1;
    if (!exited) {
        kill(child, SIGKILL);
        while (waitpid(child, &status, 0) < 0 && errno == EINTR) {}
    }
    int old_flags = fcntl(output[0], F_GETFL);
    if (old_flags >= 0) fcntl(output[0], F_SETFL, old_flags | O_NONBLOCK);
    for (;;) {
        char block[4096];
        ssize_t n = read(output[0], block, sizeof(block));
        if (n <= 0) break;
        uint32_t copy = (uint32_t)n > MAX_OUTPUT - *used ? MAX_OUTPUT - *used : (uint32_t)n;
        memcpy(data + *used, block, copy);
        *used += copy;
        if (copy < (uint32_t)n) *truncated = 1;
    }
    close(output[0]);
    for (int i = 0; i < 60 && !group_empty(); i++) usleep(20000);
    if (!group_empty()) stopping = 1;
    if (!admitted || stopping) return 125;
    if (timed_out) return 124;
    return WIFEXITED(status) ? WEXITSTATUS(status) : 128 + WTERMSIG(status);
}

static void serve(int fd) {
    struct ucred peer;
    socklen_t size = sizeof(peer);
    if (getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &peer, &size) || peer.uid != BROKER_UID) return;
    struct timeval timeout = {.tv_sec = 3};
    if (setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) ||
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout))) return;
    uint32_t encoded;
    if (read_all(fd, &encoded, sizeof(encoded))) return;
    uint32_t length = ntohl(encoded);
    if (!length || length > MAX_COMMAND) return;
    char command[MAX_COMMAND + 1];
    if (read_all(fd, command, length) || memchr(command, 0, length)) return;
    command[length] = 0;
    char data[MAX_OUTPUT];
    uint32_t used = 0, truncated = 0;
    int status = run_job(command, data, &used, &truncated);
    uint32_t header[] = {htonl((uint32_t)status), htonl(used), htonl(truncated)};
    if (write_all(fd, header, sizeof(header)) == 0) write_all(fd, data, used);
}

static void verify_directory(const char *path, uid_t uid, gid_t gid, mode_t mode) {
    struct stat st;
    if (lstat(path, &st) || !S_ISDIR(st.st_mode) || st.st_uid != uid || st.st_gid != gid ||
        (st.st_mode & 07777) != mode) {
        errno = EPERM;
        fail(path);
    }
}

static void bind_readonly(const char *source, const char *target, unsigned long flags) {
    if (mount(source, target, NULL, MS_BIND, NULL) ||
        mount(NULL, target, NULL, MS_BIND | MS_REMOUNT | MS_RDONLY | MS_NOSUID | flags, NULL))
        fail(target);
}

int main(void) {
    if (getuid() != 0 || geteuid() != 0) { errno = EPERM; fail("root launch"); }
    umask(0077);
    verify_directory(BASE, 0, 0, 0711);
    verify_directory(BASE "/run", 0, BROKER_UID, 0710);
    verify_directory(WORKSPACE, JOB_UID, WORKSPACE_GID, 02770);
    verify_directory(JAIL, 0, 0, 0755);
    verify_directory(JAIL "/work", 0, 0, 0755);
    verify_directory(BASE "/freezer", 0, 0, 0700);
    int lock = open(BASE "/runner.lock", O_WRONLY | O_CREAT | O_CLOEXEC | O_NOFOLLOW, 0600);
    if (lock < 0 || flock(lock, LOCK_EX | LOCK_NB)) fail("runner lock");
    if (unshare(CLONE_NEWNS | CLONE_NEWNET) ||
        mount(NULL, "/", NULL, MS_REC | MS_PRIVATE, NULL) ||
        mount(WORKSPACE, JAIL "/work", NULL, MS_BIND, NULL) ||
        mount(NULL, JAIL "/work", NULL, MS_BIND | MS_REMOUNT | MS_NOSUID | MS_NODEV | MS_NOEXEC, NULL))
        fail("private network and workspace mount");
    verify_directory(BASE "/python", 0, 0, 0755);
    verify_directory(BASE "/device", 0, 0, 0755);
    verify_directory(JAIL "/python", 0, 0, 0755);
    verify_directory(JAIL "/device", 0, 0, 0755);
    verify_directory(JAIL "/dev", 0, 0, 0755);
    bind_readonly(BASE "/python", JAIL "/python", MS_NODEV);
    bind_readonly(BASE "/device", JAIL "/device", MS_NODEV | MS_NOEXEC);
    bind_readonly("/dev/urandom", JAIL "/dev/urandom", MS_NOEXEC);
    bind_readonly("/dev/null", JAIL "/dev/null", MS_NOEXEC);
    struct statvfs mount_information;
    unsigned long flags = ST_NOSUID | ST_NODEV | ST_NOEXEC;
    if (statvfs(JAIL "/work", &mount_information) || (mount_information.f_flag & flags) != flags)
        fail("workspace mount flags");
    if (mount("none", BASE "/freezer", "cgroup", MS_NOSUID | MS_NODEV | MS_NOEXEC, "freezer") ||
        (mkdir(GROUP, 0700) && errno != EEXIST) || !group_empty())
        fail("dedicated process freezer");
    struct stat stale;
    if (lstat(ENDPOINT, &stale) == 0 && (!S_ISSOCK(stale.st_mode) || stale.st_uid != 0 || unlink(ENDPOINT)))
        fail("runner address");
    int listener = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    struct sockaddr_un address = {.sun_family = AF_UNIX, .sun_path = ENDPOINT};
    if (listener < 0 || bind(listener, (struct sockaddr *)&address, sizeof(address)) ||
        chown(ENDPOINT, 0, BROKER_UID) || chmod(ENDPOINT, 0660) || listen(listener, 2))
        fail("runner listener");

    struct sigaction stop_action = {.sa_handler = stop_requested};
    sigemptyset(&stop_action.sa_mask);
    if (sigaction(SIGTERM, &stop_action, NULL) || sigaction(SIGINT, &stop_action, NULL) ||
        signal(SIGPIPE, SIG_IGN) == SIG_ERR) fail("runner signals");
    puts("SHARP_TERMINAL_RUNNER_READY");
    fflush(stdout);
    while (!stopping) {
        int client = accept4(listener, NULL, NULL, SOCK_CLOEXEC);
        if (client < 0) {
            if (errno == EINTR) continue;
            fail("runner accept");
        }
        serve(client);
        close(client);
    }
    close(listener);
    unlink(ENDPOINT);
    return 0;
}
