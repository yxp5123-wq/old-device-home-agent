#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/un.h>
#include <unistd.h>

#define MAX_PHOTO (8 * 1024 * 1024)
#define SOCKET "/device/socket"

static const char usage[] =
    "用法\n"
    "  sharp-device camera list\n"
    "  sharp-device camera photo front|back 输出文件.jpg\n"
    "  sharp-device sensor list\n"
    "  sharp-device sensor light|proximity|acceleration|gyroscope|magnetic|gravity|linear-acceleration|rotation\n"
    "  sharp-device battery\n"
    "  sharp-device torch status|off\n"
    "  sharp-device torch 亮度(1–200) 秒数(1–3600)\n";

static int write_all(int fd, const char *data, size_t size) {
    while (size > 0) {
        ssize_t n = write(fd, data, size);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        data += n;
        size -= (size_t)n;
    }
    return 0;
}

static int small_int(const char *value, long max, long *out) {
    char *end;
    errno = 0;
    *out = strtol(value, &end, 10);
    return !errno && end != value && *end == '\0' && *out >= 1 && *out <= max;
}

static int safe_path(const char *name) {
    if (!*name || *name == '/' || !strcmp(name, ".") || !strcmp(name, "..") ||
        !strncmp(name, "../", 3) || strstr(name, "/../") || strstr(name, "/..") ||
        strpbrk(name, "\"\\\r\n\t")) return 0;
    for (const unsigned char *p = (const unsigned char *)name; *p; ++p)
        if (*p < 32) return 0;
    return 1;
}

static int connect_device(void) {
    int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (fd < 0) return -1;
    struct sockaddr_un address = {.sun_family = AF_UNIX, .sun_path = SOCKET};
    struct timeval timeout = {.tv_sec = 8, .tv_usec = 750000};
    struct ucred peer;
    socklen_t length = sizeof(peer);
    if (setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) ||
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout)) ||
        connect(fd, (struct sockaddr *)&address, sizeof(address)) ||
        getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &peer, &length) || peer.uid != 0) {
        int saved = errno ? errno : EPERM;
        close(fd);
        errno = saved;
        return -1;
    }
    return fd;
}

static int copy_photo(FILE *reply, int file, long size) {
    char buffer[8192];
    while (size > 0) {
        size_t wanted = size < (long)sizeof(buffer) ? (size_t)size : sizeof(buffer);
        size_t n = fread(buffer, 1, wanted, reply);
        if (!n || write_all(file, buffer, n)) return -1;
        size -= (long)n;
    }
    return 0;
}

int main(int argc, char **argv) {
    if (argc == 2 && !strcmp(argv[1], "--help")) {
        fputs(usage, stdout);
        return 0;
    }
    char request[512];
    const char *output = NULL;
    long level, seconds;
    if (argc == 3 && !strcmp(argv[1], "camera") && !strcmp(argv[2], "list")) {
        strcpy(request, "{\"op\":\"cameras\"}\n");
    } else if (argc == 5 && !strcmp(argv[1], "camera") && !strcmp(argv[2], "photo") &&
               (!strcmp(argv[3], "front") || !strcmp(argv[3], "back")) && safe_path(argv[4])) {
        snprintf(request, sizeof(request), "{\"op\":\"photo\",\"name\":\"%s\"}\n", argv[3]);
        output = argv[4];
    } else if (argc == 3 && !strcmp(argv[1], "sensor")) {
        size_t n = strlen(argv[2]);
        if (!n || n > 30 || strspn(argv[2], "abcdefghijklmnopqrstuvwxyz-") != n) goto invalid;
        if (!strcmp(argv[2], "list")) strcpy(request, "{\"op\":\"sensors\"}\n");
        else snprintf(request, sizeof(request), "{\"op\":\"sensor\",\"name\":\"%s\"}\n", argv[2]);
    } else if (argc == 2 && !strcmp(argv[1], "battery")) {
        strcpy(request, "{\"op\":\"battery\"}\n");
    } else if (argc == 3 && !strcmp(argv[1], "torch") && !strcmp(argv[2], "status")) {
        strcpy(request, "{\"op\":\"torch-status\"}\n");
    } else if (argc == 3 && !strcmp(argv[1], "torch") && !strcmp(argv[2], "off")) {
        strcpy(request, "{\"op\":\"torch\"}\n");
    } else if (argc == 4 && !strcmp(argv[1], "torch") && small_int(argv[2], 200, &level) &&
               small_int(argv[3], 3600, &seconds)) {
        snprintf(request, sizeof(request), "{\"op\":\"torch\",\"level\":%ld,\"seconds\":%ld}\n",
                 level, seconds);
    } else {
        goto invalid;
    }

    signal(SIGPIPE, SIG_IGN);
    int fd = connect_device();
    if (fd < 0) { perror("local device service"); return 1; }
    FILE *reply = fdopen(fd, "r");
    if (!reply) { close(fd); perror("device response"); return 1; }
    int file = -1;
    int result = 1;
    if (output) {
        file = open(output, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0664);
        if (file < 0) { perror(output); goto done; }
    }
    if (write_all(fd, request, strlen(request))) { perror("device request"); goto done; }
    char header[8192];
    if (!fgets(header, sizeof(header), reply) || !strchr(header, '\n')) {
        fputs("device response timed out or was incomplete\n", stderr);
        goto done;
    }
    if (!strstr(header, "\"ok\":true")) { fputs(header, stderr); goto done; }
    if (!output) {
        fputs(header, stdout);
    } else {
        const char *count = strstr(header, "\"bytes\":");
        long size = count ? strtol(count + 8, NULL, 10) : 0;
        if (size < 4 || size > MAX_PHOTO || copy_photo(reply, file, size)) {
            fputs("incomplete camera image\n", stderr);
            goto done;
        }
        printf("{\"ok\":true,\"file\":\"%s\",\"bytes\":%ld,\"camera\":\"%s\"}\n",
               output, size, argv[3]);
    }
    result = 0;
done:
    if (file >= 0) {
        close(file);
        if (result) unlink(output);
    }
    fclose(reply);
    return result;
invalid:
    fputs(usage, stderr);
    return 2;
}
