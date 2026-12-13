// The pinned HEV TCP session calls this hook before connecting to the
// in-process proxy. SO_RCVBUF on the Go peer alone leaves TCP send autotuning
// free to acknowledge megabytes into the phone's local queue.
#include <sys/socket.h>
#include "hev-socks5-client.h"
#include "hev-socks5-session.h"

extern int __real_hev_socks5_session_bind(HevSocks5 *, int, const struct sockaddr *);

int __wrap_hev_socks5_session_bind(HevSocks5 *session, int fd, const struct sockaddr *dest) {
    int result = __real_hev_socks5_session_bind(session, fd, dest);
    if (result < 0)
        return result;

    int type;
    socklen_t len = sizeof(type);
    if (getsockopt(fd, SOL_SOCKET, SO_TYPE, &type, &len) == 0 && type == SOCK_STREAM) {
        // One 32 KiB proxy read block. Linux may double the socket allowance.
        // If a kernel declines the hint, the receiving side still limits reads.
        const int size = 32 * 1024;
        (void)setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &size, sizeof(size));
    }
    return result;
}
