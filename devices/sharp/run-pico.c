#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <unistd.h>

static const uid_t runtime_uid = 9999;
static const gid_t internet_gid = 3003;
static void fail(const char *s) { perror(s); exit(1); }
static void join(char *out, const char *parent, const char *name) {
    if (snprintf(out, PATH_MAX, "%s/%s", parent, name) >= PATH_MAX) {
        errno = ENAMETOOLONG; fail("runtime path");
    }
}
static void write_check(const char *workspace) {
    char path[PATH_MAX];
    join(path, workspace, ".environment-check-XXXXXX");
    int fd = mkstemp(path);
    if (fd < 0) fail("workspace write");
    if (unlink(path) || close(fd)) fail("workspace cleanup");
}
int main(int argc, char **argv) {
    if (argc < 3 || (strcmp(argv[1], "main") && strcmp(argv[1], "archive"))) {
        fprintf(stderr, "usage: run-pico main|archive env-check|<picoclaw command> [arguments]\n");
        return 64;
    }
    char root[PATH_MAX], bin[PATH_MAX], home[PATH_MAX], state[PATH_MAX];
    char workspace[PATH_MAX], tmp[PATH_MAX], ca[PATH_MAX];
    ssize_t n = readlink("/proc/self/exe", root, sizeof(root)-1);
    if (n < 0 || n >= (ssize_t)sizeof(root)-1) fail("launcher location");
    root[n] = 0;
    char *tail = strrchr(root, '/');
    if (!tail) return 1;
    *tail = 0;
    join(bin, root, "picoclaw");
    tail = strrchr(root, '/');
    if (!tail) return 1;
    *tail = 0;
    join(home, root, argv[1]);
    join(state, home, ".picoclaw");
    join(workspace, state, "workspace");
    join(tmp, home, "tmp");
    join(ca, root, "ca-certificates.crt");
    if (geteuid() == 0) {
        if (setgroups(1, &internet_gid) || setgid(runtime_uid) || setuid(runtime_uid))
            fail("drop runtime privileges");
    }
    if (getuid() != runtime_uid || geteuid() != runtime_uid || getegid() != runtime_uid) {
        fprintf(stderr, "expected unprivileged runtime identity\n"); return 1;
    }
    if (clearenv() || setenv("HOME", home, 1) || setenv("PICOCLAW_HOME", state, 1) ||
        setenv("PATH", "/system/bin:/system/xbin", 1) || setenv("TMPDIR", tmp, 1) ||
        setenv("SSL_CERT_FILE", ca, 1) || setenv("LANG", "C", 1) || setenv("NO_COLOR", "1", 1))
        fail("runtime environment");
    umask(0077);
    struct rlimit core = {0, 0};
    if (setrlimit(RLIMIT_CORE, &core) || chdir(workspace)) fail("runtime working directory");
    if (!strcmp(argv[2], "env-check")) {
        write_check(workspace);
        printf("uid=%u gid=%u home=%s state=%s workspace=%s writable=yes\n",
               (unsigned)getuid(), (unsigned)getegid(), home, state, workspace);
        return 0;
    }
    argv[1] = bin;
    execv(bin, argv + 1);
    fail("start picoclaw");
}
