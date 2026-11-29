#define _GNU_SOURCE
#include <fcntl.h>
#include <grp.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <unistd.h>

#define BASE "/data/zsk-smart-speaker/terminal"
#define TOKEN "/data/zsk-smart-speaker/voice/local.json"
#define CONTROLLER_UID 19998

static void fail(const char *action) {
    perror(action);
    exit(1);
}

static int private_config(void) {
    struct stat info;
    int fd = open(TOKEN, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0 || fstat(fd, &info) || !S_ISREG(info.st_mode) ||
        info.st_uid != 0 || (info.st_mode & 007)) fail("local authentication configuration");
    return fd;
}

static void reset_environment(void) {
    struct rlimit core = {0, 0};
    if (setrlimit(RLIMIT_CORE, &core) || clearenv() ||
        setenv("PATH", "/system/bin:/system/xbin", 1) ||
        setenv("GOMAXPROCS", "1", 1) || setenv("GOMEMLIMIT", "24MiB", 1))
        fail("runtime environment");
    umask(0077);
}

static void controller(const char *mode, int key) {
    if (dup2(key, STDIN_FILENO) < 0) fail("local authentication input");
    if (key != STDIN_FILENO) close(key);
    gid_t network = 3003;
    if (setgroups(1, &network) || setgid(CONTROLLER_UID) ||
        setuid(CONTROLLER_UID) || geteuid() != CONTROLLER_UID)
        fail("controller identity");
    reset_environment();
    execl(BASE "/bin/sharp-terminal", "sharp-terminal", mode, (char *)0);
    fail("terminal controller");
}

static pid_t fork_logged(const char *path) {
    int log = open(path, O_WRONLY | O_CREAT | O_APPEND | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (log < 0) fail(path);
    pid_t child = fork();
    if (child < 0) fail("fork");
    if (child == 0) {
        if (setsid() < 0 || dup2(log, STDOUT_FILENO) < 0 || dup2(log, STDERR_FILENO) < 0)
            fail("runtime log");
    }
    close(log);
    return child;
}

int main(int argc, char **argv) {
    if (getuid() != 0 || geteuid() != 0 || argc < 2) return 1;
    umask(0077);
    if (argc == 3 && !strcmp(argv[1], "device-start")) {
        pid_t device = fork_logged(BASE "/device.log");
        if (device == 0) {
            int input = open("/dev/null", O_RDONLY | O_CLOEXEC);
            if (input < 0 || dup2(input, STDIN_FILENO) < 0) fail("device input");
            if (input != STDIN_FILENO) close(input);
            reset_environment();
            execl(BASE "/bin/sharp-device-server", "sharp-device-server", argv[2], (char *)0);
            fail("device server");
        }
        printf("device_pid=%ld\n", (long)device);
        return 0;
    }
    if (argc != 2) return 1;
    int key = private_config();
    if (!strcmp(argv[1], "check")) controller("check", key);
    if (strcmp(argv[1], "start")) return 2;

    pid_t runner = fork_logged(BASE "/runner.log");
    if (runner == 0) {
        close(key);
        int input = open("/dev/null", O_RDONLY | O_CLOEXEC);
        if (input < 0 || dup2(input, STDIN_FILENO) < 0) fail("runner input");
        if (input != STDIN_FILENO) close(input);
        reset_environment();
        execl(BASE "/bin/sharp-terminal-runner", "sharp-terminal-runner", (char *)0);
        fail("terminal runner");
    }

    pid_t web = fork_logged(BASE "/controller.log");
    if (web == 0) controller("serve", key);
    close(key);
    printf("runner_pid=%ld controller_pid=%ld\n", (long)runner, (long)web);
    return 0;
}
