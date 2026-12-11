#ifndef ALLMY_X11_LINUX_H
#define ALLMY_X11_LINUX_H
#include "portal_linux.h"
#include <xcb/xcb.h>
#include <xcb/xcbext.h>
#include <xcb/randr.h>
#include <sys/socket.h>
#include <sys/types.h>
#include <poll.h>
#include <stdlib.h>
#include <errno.h>

typedef struct {
    am_portal *login;
    xcb_connection_t *conn;
    xcb_screen_t *screen;
    int16_t x, y;
    uint16_t w, h;
    char *display;
    gboolean peer_session_verified;
} am_x11;

// Only the canonical local Unix display :N, optionally .0. No TCP,
// SSH-forwarded display or Xwayland capture is permitted.
static gboolean am_x11_display_valid(const char *display) {
    if (!display || *display++ != ':' || !g_ascii_isdigit(*display)) return FALSE;
    unsigned digits = 0;
    while (g_ascii_isdigit(*display)) { display++; if (++digits > 5) return FALSE; }
    return !*display || g_str_equal(display, ".0");
}

// A blank (not missing) logind Display permits only a connection probe.
// Capture requires positive proof that the connected native Xorg server
// belongs to the pinned local X11 login. An explicit mismatch never falls
// back to the agent environment or peer proof.
static gboolean am_x11_display_matches(const char *env, const char *reported,
                                        gboolean probing, gboolean verified) {
    if (!am_x11_display_valid(env) || !reported) return FALSE;
    if (!*reported) return probing || verified;
    if (!am_x11_display_valid(reported)) return FALSE;
    const char *dot = strchr(env, '.');
    const char *other = strchr(reported, '.');
    size_t len = dot ? (size_t)(dot - env) : strlen(env);
    size_t n = other ? (size_t)(other - reported) : strlen(reported);
    return len == n && !strncmp(env, reported, n);
}

static gboolean am_x11_server_exe(const char *exe) {
    if (!exe || *exe != '/') return FALSE;
    const char *base = strrchr(exe, '/');
    return g_str_equal(base + 1, "Xorg") || g_str_equal(base + 1, "Xorg.bin");
}

static gboolean am_x11_peer_matches(const char *exe, const char *expected,
                                     const char *actual) {
    return am_x11_server_exe(exe) && expected && *expected && actual &&
        g_str_equal(expected, actual);
}

// Linux SO_PEERCRED identifies the server on this specific Unix socket.
// GetSessionByPID independently binds it to logind's selected session.
// Do not inspect process environment, Xauthority contents or screen pixels.
// A server outside the session, unreadable executable, or missing session
// attribution cannot use the blank-Display fallback.
static gboolean am_x11_verify_peer(am_x11 *x) {
    struct { pid_t pid; uid_t uid; gid_t gid; } cred = {0};
    socklen_t len = sizeof(cred);
    if (getsockopt(xcb_get_file_descriptor(x->conn), SOL_SOCKET, SO_PEERCRED,
                   &cred, &len) || len != sizeof(cred) || cred.pid <= 1) return FALSE;
    if (cred.uid != 0 && cred.uid != getuid()) return FALSE;
    gchar *proc = g_strdup_printf("/proc/%ld/exe", (long)cred.pid);
    gchar *exe = g_file_read_link(proc, NULL);
    g_free(proc);
    if (!am_x11_server_exe(exe)) { g_free(exe); return FALSE; }
    am_portal *p = x->login;
    GVariant *reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
        "/org/freedesktop/login1", "org.freedesktop.login1.Manager",
        "GetSessionByPID", g_variant_new("(u)", (guint32)cred.pid),
        G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NO_AUTO_START, 500, p->cancel, NULL);
    const char *actual = NULL;
    if (reply) g_variant_get(reply, "(&o)", &actual);
    gboolean valid = am_x11_peer_matches(exe, p->login_session, actual);
    if (reply) g_variant_unref(reply);
    g_free(exe);
    return valid;
}

// Fixed diagnostic vocabulary only; never log display names, session paths,
// backend error messages, screen content or credentials.
static gboolean am_x11_fail(am_x11 *x, const char *reason) {
    x->login->diagnostic = reason;
    return FALSE;
}

static gboolean am_x11_login_ok(am_x11 *x) {
    am_portal *p = x->login;
    if (!p->system || !p->login_session || g_cancellable_is_cancelled(p->cancel))
        return am_x11_fail(x, "X11 login unavailable or canceled");
    GVariant *reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
        p->login_session, "org.freedesktop.DBus.Properties", "GetAll",
        g_variant_new("(s)", "org.freedesktop.login1.Session"),
        G_VARIANT_TYPE("(a{sv})"), G_DBUS_CALL_FLAGS_NO_AUTO_START, 500, p->cancel, NULL);
    if (!reply) return am_x11_fail(x, "X11 logind query failed");
    GVariant *props;
    g_variant_get(reply, "(@a{sv})", &props);
    const char *kind = "", *display = "", *seat = "", *seatpath = "";
    int classification = am_login_classify(props, (guint32)getuid());
    const char *reason = NULL;
    if (classification != 2)
        reason = classification == 1 ? "X11 local session locked" :
                 classification == 0 ? "X11 local session inactive or ineligible" :
                 "X11 logind session properties invalid";
    else if (!g_variant_lookup(props, "Type", "&s", &kind) || !g_str_equal(kind, "x11"))
        reason = "X11 session type changed";
    else if (!g_variant_lookup(props, "Display", "&s", &display))
        reason = "X11 logind display property missing";
    else if (!g_variant_lookup(props, "Seat", "(&s&o)", &seat, &seatpath) || !*seat)
        reason = "X11 local seat unavailable";
    else if (!am_x11_display_matches(x->display, display, !x->conn, x->peer_session_verified))
        reason = "X11 display session binding failed";
    g_variant_unref(props);
    g_variant_unref(reply);
    return reason ? am_x11_fail(x, reason) : TRUE;
}

// Reply wait is bounded and cancel-aware; XCB reports protocol/connection
// errors rather than terminating the entire GTK process on server loss.
static const char *am_x11_reply_reason(int canceled, int connection_error) {
    if (canceled) return "X11 reply canceled";
    if (connection_error) return "X11 connection failed";
    return "X11 reply timeout";
}

static void *am_x11_reply_failed(am_x11 *x, const char *operation,
                                 const char *reason, int code) {
    am_x11_fail(x, reason);
    g_message("allmy capture X11 operation=%s reason=%s code=%d",
              operation, reason, code);
    return NULL;
}

static void *am_x11_reply(am_x11 *x, unsigned seq, const char *operation) {
    gint64 deadline = g_get_monotonic_time() + 1000000;
    if (xcb_flush(x->conn) <= 0)
        return am_x11_reply_failed(x, operation, "X11 request flush failed",
                                   xcb_connection_has_error(x->conn));
    while (!g_cancellable_is_cancelled(x->login->cancel) &&
           !xcb_connection_has_error(x->conn) && g_get_monotonic_time() < deadline) {
        void *reply = NULL;
        xcb_generic_error_t *error = NULL;
        if (xcb_poll_for_reply(x->conn, seq, &reply, &error)) {
            if (error) {
                int code = error->error_code;
                free(error); free(reply);
                return am_x11_reply_failed(x, operation, "X11 protocol error", code);
            }
            if (!reply)
                return am_x11_reply_failed(x, operation, "X11 empty reply", 0);
            return reply;
        }
        struct pollfd fd = { .fd = xcb_get_file_descriptor(x->conn), .events = POLLIN };
        int result = poll(&fd, 1, 25);
        if (result < 0 && errno != EINTR)
            return am_x11_reply_failed(x, operation, "X11 poll failed", errno);
        if (result > 0 && (fd.revents & (POLLERR | POLLHUP | POLLNVAL)))
            return am_x11_reply_failed(x, operation, "X11 socket poll error", fd.revents);
    }
    int code = xcb_connection_has_error(x->conn);
    return am_x11_reply_failed(x, operation,
        am_x11_reply_reason(g_cancellable_is_cancelled(x->login->cancel), code), code);
}

static gboolean am_x11_bounds(int x, int y, unsigned w, unsigned h, unsigned rootw, unsigned rooth) {
    return x >= 0 && y >= 0 && w > 0 && h > 0 && w <= 3840 && h <= 2160 &&
        (unsigned)x + w <= rootw && (unsigned)y + h <= rooth;
}

static gboolean am_x11_geometry(am_x11 *x, int16_t *left, int16_t *top, uint16_t *w, uint16_t *h) {
    xcb_get_geometry_reply_t *root = am_x11_reply(x, xcb_get_geometry(x->conn, x->screen->root).sequence, "GetGeometry");
    if (!root) return FALSE;
    unsigned rw = root->width, rh = root->height;
    gboolean depth_ok = root->depth == x->screen->root_depth;
    free(root);
    if (!depth_ok) return am_x11_fail(x, "X11 root depth changed");
    xcb_randr_get_monitors_reply_t *reply = am_x11_reply(x,
        xcb_randr_get_monitors(x->conn, x->screen->root, 1).sequence, "RandR.GetMonitors");
    if (!reply) return FALSE;
    xcb_randr_monitor_info_iterator_t it = xcb_randr_get_monitors_monitors_iterator(reply);
    unsigned count = 0, primary = 0;
    int16_t a = 0, b = 0;
    uint16_t c = 0, d = 0;
    for (; it.rem; xcb_randr_monitor_info_next(&it)) {
        if (++count > 32) { free(reply); return am_x11_fail(x, "X11 monitor count exceeded"); }
        if (count == 1 || it.data->primary) {
            a = it.data->x; b = it.data->y; c = it.data->width; d = it.data->height;
        }
        if (it.data->primary) primary++;
    }
    free(reply);
    if (!count || primary > 1 || (count != 1 && primary != 1))
        return am_x11_fail(x, "X11 primary monitor unavailable or ambiguous");
    if (!am_x11_bounds(a, b, c, d, rw, rh))
        return am_x11_fail(x, "X11 monitor bounds invalid");
    *left = a; *top = b; *w = c; *h = d;
    return TRUE;
}

static gboolean am_x11_format(am_x11 *x) {
    const xcb_setup_t *setup = xcb_get_setup(x->conn);
    if (!setup || setup->image_byte_order != XCB_IMAGE_ORDER_LSB_FIRST ||
        x->screen->root_depth != 24) return FALSE;
    gboolean format = FALSE, visual = FALSE;
    for (xcb_format_iterator_t it = xcb_setup_pixmap_formats_iterator(setup); it.rem; xcb_format_next(&it))
        if (it.data->depth == 24 && it.data->bits_per_pixel == 32 && it.data->scanline_pad == 32) format = TRUE;
    for (xcb_depth_iterator_t d = xcb_screen_allowed_depths_iterator(x->screen); d.rem; xcb_depth_next(&d))
        for (xcb_visualtype_iterator_t v = xcb_depth_visuals_iterator(d.data); v.rem; xcb_visualtype_next(&v))
            if (v.data->visual_id == x->screen->root_visual && v.data->_class == XCB_VISUAL_CLASS_TRUE_COLOR &&
                v.data->red_mask == 0xff0000 && v.data->green_mask == 0x00ff00 &&
                v.data->blue_mask == 0x0000ff) visual = TRUE;
    return format && visual;
}

static void am_x11_free(am_x11 *x) {
    if (x->conn) xcb_disconnect(x->conn);
    g_free(x->display);
    am_portal_free(x->login);
    g_free(x);
}

static am_x11 *am_x11_new(am_portal *login) {
    // Caller owns login until success. No X11 fallback after a portal denial.
    const char *display = g_getenv("DISPLAY");
    if (!am_x11_display_valid(display)) {
        login->diagnostic = "X11 local display invalid";
        return NULL;
    }
    if (!am_open_login(login)) return NULL;
    am_x11 *x = g_try_malloc0(sizeof(*x));
    if (!x) return NULL;
    x->login = login;
    x->display = g_strdup(display);
    if (!am_x11_login_ok(x)) goto fail;
    int screen = 0;
    x->conn = xcb_connect(x->display, &screen);
    if (!x->conn || xcb_connection_has_error(x->conn) || screen != 0) {
        am_x11_fail(x, "X11 local connection or screen unavailable");
        goto fail;
    }
    struct sockaddr_storage peer;
    socklen_t len = sizeof(peer);
    if (getpeername(xcb_get_file_descriptor(x->conn), (struct sockaddr *)&peer, &len) ||
        peer.ss_family != AF_UNIX) {
        am_x11_fail(x, "X11 nonlocal socket rejected");
        goto fail;
    }
    x->peer_session_verified = am_x11_verify_peer(x);
    if (!am_x11_login_ok(x)) goto fail;
    g_message("allmy capture native X11 session verified; peer_session=%d",
        x->peer_session_verified);
    xcb_screen_iterator_t it = xcb_setup_roots_iterator(xcb_get_setup(x->conn));
    if (!it.rem) { am_x11_fail(x, "X11 root screen unavailable"); goto fail; }
    x->screen = it.data;
    if (!am_x11_format(x)) { am_x11_fail(x, "X11 root format unsupported"); goto fail; }
    xcb_randr_query_version_reply_t *ver = am_x11_reply(x, xcb_randr_query_version(x->conn, 1, 5).sequence, "RandR.QueryVersion");
    if (!ver) goto fail;
    gboolean supported = ver->major_version > 1 || (ver->major_version == 1 && ver->minor_version >= 5);
    free(ver);
    if (!supported) { am_x11_fail(x, "X11 RandR version unsupported"); goto fail; }
    if (!am_x11_geometry(x, &x->x, &x->y, &x->w, &x->h) || !am_x11_login_ok(x)) goto fail;
    return x;
fail:
    if (x->conn) xcb_disconnect(x->conn);
    g_free(x->display);
    g_free(x);
    return NULL;
}

static gboolean am_x11_same_geometry(am_x11 *x) {
    int16_t a,b; uint16_t c,d;
    if (!am_x11_geometry(x,&a,&b,&c,&d)) return FALSE;
    if (a!=x->x || b!=x->y || c!=x->w || d!=x->h)
        return am_x11_fail(x, "X11 monitor geometry changed");
    return TRUE;
}

static const char *am_x11_frame_reason(int depth_ok, int visual_ok, int size_ok) {
    if (!depth_ok) return "X11 frame depth mismatch";
    if (!visual_ok) return "X11 frame visual mismatch";
    if (!size_ok) return "X11 frame size mismatch";
    return NULL;
}

static int am_x11_next(am_x11 *x, uint8_t *data, size_t n) {
    if (n != (size_t)x->w * x->h * 4)
        return am_x11_fail(x, "X11 capture buffer size mismatch");
    if (!am_x11_login_ok(x) || !am_x11_same_geometry(x)) return 0;
    xcb_get_image_reply_t *reply = am_x11_reply(x,
        xcb_get_image(x->conn, XCB_IMAGE_FORMAT_Z_PIXMAP, x->screen->root,
            x->x, x->y, x->w, x->h, 0xffffffffu).sequence, "GetImage");
    if (!reply) return 0;
    const char *reason = am_x11_frame_reason(reply->depth == 24,
        reply->visual == x->screen->root_visual, xcb_get_image_data_length(reply) == (int)n);
    gboolean valid = reason ? am_x11_fail(x, reason) :
        (am_x11_login_ok(x) && am_x11_same_geometry(x));
    if (valid) memcpy(data, xcb_get_image_data(reply), n);
    if (xcb_get_image_data_length(reply) == (int)n) {
        volatile uint8_t *p = xcb_get_image_data(reply);
        for (size_t i = 0; i < n; ++i) p[i] = 0;
    }
    free(reply);
    return valid;
}
#endif
