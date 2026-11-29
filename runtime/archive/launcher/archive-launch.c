#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <unistd.h>

#define ROOT "/data/zsk-smart-speaker"
#define BIN ROOT "/bin/sharp-archive"
#define VOICE ROOT "/voice"

static void fail(const char *action) {
    perror(action);
    exit(1);
}

int main(int argc, char **argv) {
    if (getuid() != 0 || argc != 2 ||
        (strcmp(argv[1], "watch") && strcmp(argv[1], "run") && strcmp(argv[1], "status"))) {
        fprintf(stderr, "用法 archive-launch watch|run|status\n");
        return 1;
    }

    const int status_only = strcmp(argv[1], "status") == 0;
    const int watch = strcmp(argv[1], "watch") == 0;
    if (!status_only) {
        const int fd = open(VOICE "/deepseek.key", O_RDONLY | O_NOFOLLOW);
        struct stat st;
        if (fd < 0 || fstat(fd, &st) < 0 || st.st_uid != 0 ||
            !S_ISREG(st.st_mode) || (st.st_mode & 077) != 0) {
            fail("archive credential");
        }
        if (dup2(fd, STDIN_FILENO) < 0) fail("archive credential stdin");
        if (fd != STDIN_FILENO) close(fd);
    }

    gid_t groups[] = {3003};
    if (setgroups(1, groups) || setgid(9999) || setuid(9999) || geteuid() != 9999) {
        fail("archive runtime identity");
    }
    if (clearenv()) fail("archive runtime environment");
    struct rlimit no_core = {0, 0};
    if (setrlimit(RLIMIT_CORE, &no_core)) fail("archive resource limits");
    umask(077);

    if (watch) {
        const pid_t child = fork();
        if (child < 0) fail("archive fork");
        if (child > 0) {
            printf("%ld\n", (long)child);
            return 0;
        }
        if (setsid() < 0) fail("archive setsid");
        const int out = open(VOICE "/state/archive.log", O_WRONLY | O_CREAT | O_APPEND | O_NOFOLLOW, 0600);
        if (out < 0 || dup2(out, STDOUT_FILENO) < 0 || dup2(out, STDERR_FILENO) < 0) {
            fail("archive runtime log");
        }
        if (out > STDERR_FILENO) close(out);
    }
    execl(BIN, BIN, argv[1], (char *)0);
    fail("archive process");
}
