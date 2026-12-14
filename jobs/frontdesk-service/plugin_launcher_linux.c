//go:build linux && cgo

#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/capability.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <sched.h>
#include <signal.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mount.h>
#include <sys/prctl.h>
#include <sys/sendfile.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <unistd.h>

#if defined(__GLIBC__) && (defined(__x86_64__) || defined(__aarch64__))

enum stage {
    confirmed = 0, contract, parent_death, namespaces, private_mounts, root_mount,
    scratch_mount, pin_worker, readonly_worker, pivot, detach, readonly_root,
    descriptors, capabilities, no_new_privs, seccomp,
};

static int entered = -1;
static unsigned long fault;

int fcp_launcher_state(void) { return entered; }

static void status(enum stage step, unsigned int error) {
    unsigned char record[] = {'F', 'C', 'P', 1, step, error & 255, error >> 8};
    if (write(STDOUT_FILENO, record, sizeof(record)) != sizeof(record) || step != confirmed)
        _exit(125);
}

static void start_step(enum stage step) {
    if (fault == (unsigned long)step) status(step, ECANCELED);
}

static void checked(enum stage step, long result) {
    if (result != 0) status(step, errno ? (unsigned int)errno : EIO);
}

static void check_namespaces(const char *parent) {
    const char *paths[] = {
        "/proc/self/ns/user", "/proc/self/ns/mnt", "/proc/self/ns/net",
        "/proc/self/ns/pid", "/proc/self/ns/ipc",
    };
    if (getpid() != 1) status(namespaces, EINVAL);
    for (size_t index = 0; index < sizeof(paths) / sizeof(paths[0]); index++) {
        struct stat actual;
        char *end;
        unsigned long long expected = strtoull(parent, &end, 10);
        if (end == parent || *end != (index == 4 ? '\0' : ',')) status(namespaces, EINVAL);
        checked(namespaces, stat(paths[index], &actual));
        if (actual.st_ino == expected) status(namespaces, EEXIST);
        parent = end + 1;
    }
}

static void drop_capabilities(void) {
    struct __user_cap_header_struct header = {_LINUX_CAPABILITY_VERSION_3, 0};
    struct __user_cap_data_struct data[2] = {{0}, {0}};
    checked(capabilities, prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_CLEAR_ALL, 0L, 0L, 0L));
    for (unsigned long cap = 0; ; cap++) {
        if (prctl(PR_CAPBSET_DROP, cap, 0L, 0L, 0L) == 0) continue;
        if (errno == EINVAL) break;
        status(capabilities, errno);
    }
    checked(capabilities, syscall(SYS_capset, &header, data));
}

#if defined(__x86_64__)
#define NATIVE_ARCH AUDIT_ARCH_X86_64
#else
#define NATIVE_ARCH AUDIT_ARCH_AARCH64
#endif

#define RESULT(action) BPF_STMT(BPF_RET | BPF_K, action)
#define IS(value, on_yes, on_no) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, value, on_yes, on_no)
#define LOAD(field) BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, field))
#define ALLOW(call) IS(SYS_##call, 0, 1), RESULT(SECCOMP_RET_ALLOW)
#define DENY (SECCOMP_RET_ERRNO | EPERM)
#define THREAD_FLAGS (CLONE_VM | CLONE_FS | CLONE_FILES | CLONE_SIGHAND | CLONE_SYSVSEM | CLONE_THREAD)
#define PTHREAD_EXTRAS (CLONE_SETTLS | CLONE_PARENT_SETTID | CLONE_CHILD_CLEARTID)

static void lock_syscalls(void) {
    struct sock_filter filter[] = {
        LOAD(arch), IS(NATIVE_ARCH, 1, 0), RESULT(SECCOMP_RET_KILL_PROCESS),
        LOAD(nr),
#if defined(__x86_64__)
        BPF_JUMP(BPF_JMP | BPF_JGE | BPF_K, 0x40000000, 0, 1), RESULT(SECCOMP_RET_KILL_PROCESS),
#endif
        IS(SYS_clone3, 0, 1), RESULT(SECCOMP_RET_ERRNO | ENOSYS),
        IS(SYS_clone, 0, 7),
        LOAD(args[0]), BPF_STMT(BPF_ALU | BPF_AND | BPF_K, ~PTHREAD_EXTRAS),
        IS(THREAD_FLAGS, 0, 3),
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[0]) + 4),
        IS(0, 0, 1), RESULT(SECCOMP_RET_ALLOW), RESULT(DENY),
        IS(SYS_tgkill, 0, 4),
        LOAD(args[0]), IS(1, 0, 1), RESULT(SECCOMP_RET_ALLOW), RESULT(DENY),
        ALLOW(read), ALLOW(write), ALLOW(readv), ALLOW(writev), ALLOW(close),
        ALLOW(openat), ALLOW(fstat), ALLOW(newfstatat), ALLOW(statx), ALLOW(getdents64),
        ALLOW(lseek), ALLOW(pread64), ALLOW(pwrite64), ALLOW(ftruncate),
        ALLOW(getcwd), ALLOW(readlinkat), ALLOW(fcntl), ALLOW(mkdirat), ALLOW(unlinkat),
        ALLOW(renameat), ALLOW(renameat2),
#if defined(__x86_64__)
        ALLOW(readlink), ALLOW(getrlimit),
#endif
        ALLOW(brk), ALLOW(mmap), ALLOW(munmap), ALLOW(mprotect), ALLOW(madvise),
        ALLOW(getpid), ALLOW(gettid), ALLOW(getrandom), ALLOW(sched_getaffinity), ALLOW(sched_yield),
        ALLOW(clock_gettime), ALLOW(nanosleep), ALLOW(clock_nanosleep), ALLOW(futex), ALLOW(restart_syscall),
        ALLOW(rt_sigaction), ALLOW(rt_sigprocmask), ALLOW(rt_sigreturn), ALLOW(sigaltstack),
        ALLOW(set_robust_list), ALLOW(set_tid_address), ALLOW(rseq),
        ALLOW(epoll_create1), ALLOW(epoll_ctl), ALLOW(epoll_pwait), ALLOW(epoll_pwait2), ALLOW(eventfd2),
        ALLOW(exit), ALLOW(exit_group),
        RESULT(DENY),
    };
    struct sock_fprog program = {sizeof(filter) / sizeof(filter[0]), filter};
    checked(seccomp, syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC, &program));
}

static void __attribute__((constructor)) plugin_launch(int argc, char **argv, char **envp) {
    entered = 0;
    if (argc < 2 || strcmp(argv[1], "plugin-launch") != 0) return;
    if (argc < 6 || envp[0] == NULL || strcmp(envp[0], "LANG=C") != 0 || envp[1] != NULL)
        status(contract, EINVAL);
    char *end;
    fault = strtoul(argv[4], &end, 10);
    if (end == argv[4] || *end || fault > seccomp) status(contract, EINVAL);
    start_step(contract);

    start_step(parent_death);
    checked(parent_death, prctl(PR_SET_PDEATHSIG, SIGKILL, 0L, 0L, 0L));
    struct pollfd input = {STDIN_FILENO, POLLIN, 0};
    if (poll(&input, 1, 0) != 0) status(parent_death, EPIPE);

    start_step(namespaces);
    check_namespaces(argv[3]);
    start_step(private_mounts);
    checked(private_mounts, mount(NULL, "/", NULL, MS_REC | MS_PRIVATE, NULL));
    start_step(root_mount);
    struct stat image;
    checked(root_mount, fstat(3, &image));
    if (!S_ISREG(image.st_mode) || image.st_size <= 0 || image.st_size > 128 * 1024 * 1024)
        status(root_mount, EFBIG);
    char options[80];
    snprintf(options, sizeof(options), "size=%lld,nr_inodes=32,mode=0755", (long long)image.st_size + 1048576);
    checked(root_mount, mount("tmpfs", argv[2], "tmpfs", MS_NOSUID | MS_NODEV, options));
    checked(root_mount, chdir(argv[2]));
    checked(root_mount, mkdir("old", 0700));
    checked(root_mount, mkdir("tmp", 0700));
    start_step(scratch_mount);
    checked(scratch_mount, mount("tmpfs", "tmp", "tmpfs", MS_NOSUID | MS_NODEV | MS_NOEXEC,
                                 "size=8m,nr_inodes=256,mode=0700"));
    start_step(pin_worker);
    int target = open("worker", O_CREAT | O_EXCL | O_WRONLY | O_CLOEXEC, 0500);
    if (target < 0) status(pin_worker, errno);
    off_t offset = 0;
    while (offset < image.st_size) {
        ssize_t copied = sendfile(target, 3, &offset, image.st_size - offset);
        if (copied < 0 && errno == EINTR) continue;
        if (copied <= 0) status(pin_worker, copied == 0 ? EIO : errno);
    }
    checked(pin_worker, close(target));
    start_step(readonly_worker);
    checked(readonly_worker, mount("worker", "worker", NULL, MS_BIND, NULL));
    checked(readonly_worker, mount(NULL, "worker", NULL, MS_BIND | MS_REMOUNT | MS_RDONLY | MS_NOSUID | MS_NODEV, NULL));
    start_step(pivot);
    checked(pivot, syscall(SYS_pivot_root, ".", "old"));
    checked(pivot, chdir("/"));
    start_step(detach);
    checked(detach, umount2("/old", MNT_DETACH));
    checked(detach, rmdir("/old"));
    start_step(readonly_root);
    checked(readonly_root, mount(NULL, "/", NULL, MS_REMOUNT | MS_RDONLY | MS_NOSUID | MS_NODEV, NULL));
    start_step(descriptors);
    checked(descriptors, syscall(SYS_close_range, 3U, ~0U, 0U));
    start_step(capabilities);
    drop_capabilities();
    start_step(no_new_privs);
    checked(no_new_privs, prctl(PR_SET_NO_NEW_PRIVS, 1L, 0L, 0L, 0L));
    start_step(seccomp);
    lock_syscalls();
    entered = 1;
    status(confirmed, 0);
}

#else

int fcp_launcher_state(void) { return -1; }

#endif
