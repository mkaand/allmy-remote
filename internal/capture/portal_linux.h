#ifndef ALLMY_PORTAL_LINUX_H
#define ALLMY_PORTAL_LINUX_H

#include <gio/gio.h>
#include <gio/gunixfdlist.h>
#include <pipewire/pipewire.h>
#include <spa/param/video/format-utils.h>
#if __has_include(<spa/param/buffers.h>)
#include <spa/param/buffers.h>
#else
#include <spa/param/param.h> // PipeWire 0.3.48 (Ubuntu 22.04)
#endif
#include <spa/pod/builder.h>
#include <stdint.h>
#include <string.h>
#include <unistd.h>

#define AM_PORTAL "org.freedesktop.portal.Desktop"
#define AM_PORTAL_PATH "/org/freedesktop/portal/desktop"
#define AM_CAST "org.freedesktop.portal.ScreenCast"
#define AM_LOGIN "org.freedesktop.login1"
#define AM_MAX_MAPPED (64u * 1024u * 1024u)

typedef struct {
    GMainContext *context;
    GCancellable *cancel;
    GDBusConnection *bus, *system;
    gchar *session, *login_session, *owner, *restore_token;
    guint closed_sub, owner_sub, backend_sub;
    guint32 portal_version;
    gboolean closed, backend_lost, select_dispatched, gnome_seen;
    uint32_t node;
    const gchar *diagnostic;
    struct pw_thread_loop *loop;
    struct pw_context *pw_context;
    struct pw_core *core;
    struct pw_stream *stream;
    struct spa_hook stream_listener, core_listener;
    gboolean loop_started, failed, fresh;
    uint32_t width, height;
    uint8_t *latest, *snapshot;
    gint64 last_frame;
} am_portal;

typedef struct {
    GVariant *results;
    gboolean done;
    guint32 code;
} am_response;

static void am_wipe_free(uint8_t *data, size_t size) {
    if (data) {
        volatile uint8_t *p = data;
        while (size--) *p++ = 0;
        g_free(data);
    }
}

static int am_frame_valid(uint32_t w, uint32_t h, int32_t stride,
                          uint32_t offset, uint32_t size, uint32_t max_size) {
    if (!w || w > 3840 || !h || h > 2160 ||
        stride < (int32_t)(w * 4) || stride > (int32_t)(w * 4 + 4096) ||
        max_size > AM_MAX_MAPPED || offset > max_size ||
        size > max_size - offset) return 0;
    uint64_t required = (uint64_t)(h - 1) * (uint32_t)stride + w * 4u;
    return required <= size;
}

static gchar *am_token(void) {
    gchar *token = g_uuid_string_random();
    for (gchar *c = token; *c; ++c) if (*c == '-') *c = '_';
    return token;
}

static void am_response_cb(GDBusConnection *connection, const gchar *sender,
                           const gchar *path, const gchar *interface,
                           const gchar *signal, GVariant *args, gpointer data) {
    (void)connection; (void)sender; (void)path; (void)interface; (void)signal;
    am_response *r = data;
    guint32 code;
    GVariant *results = NULL;
    if (r->done || !g_variant_is_of_type(args, G_VARIANT_TYPE("(ua{sv})"))) return;
    g_variant_get(args, "(u@a{sv})", &code, &results);
    r->done = TRUE;
    r->code = code;
    if (code == 0) r->results = results;
    else g_variant_unref(results);
}

static void am_closed_cb(GDBusConnection *connection, const gchar *sender,
                         const gchar *path, const gchar *interface,
                         const gchar *signal, GVariant *args, gpointer data) {
    (void)connection; (void)sender; (void)path; (void)interface; (void)signal; (void)args;
    ((am_portal *)data)->closed = TRUE;
}

// A compositor backend disappearing during a request cannot be treated as
// consent or success. Conservatively terminate if any desktop portal backend
// loses its owner; never restart system services or reissue consent.
static gboolean am_backend_lost(const gchar *name, const gchar *old_owner,
                                const gchar *new_owner) {
    return g_str_has_prefix(name, "org.freedesktop.impl.portal.desktop.") &&
           *old_owner && !g_str_equal(old_owner, new_owner);
}

static void am_backend_cb(GDBusConnection *connection, const gchar *sender,
                           const gchar *path, const gchar *interface,
                           const gchar *signal, GVariant *args, gpointer data) {
    (void)connection; (void)sender; (void)path; (void)interface; (void)signal;
    if (!g_variant_is_of_type(args, G_VARIANT_TYPE("(sss)"))) return;
    const gchar *name, *old_owner, *new_owner;
    g_variant_get(args, "(&s&s&s)", &name, &old_owner, &new_owner);
    if (am_backend_lost(name, old_owner, new_owner)) {
        am_portal *p = data;
        p->backend_lost = TRUE;
        p->closed = TRUE;
    }
}

static void am_pump(am_portal *p) {
    while (g_main_context_pending(p->context))
        g_main_context_iteration(p->context, FALSE);
}

static gboolean am_alive(am_portal *p) {
    am_pump(p);
    return !p->closed && !g_cancellable_is_cancelled(p->cancel) &&
           p->bus && !g_dbus_connection_is_closed(p->bus);
}

// A private message-bus connection owns exactly one capture lifetime.
// The portal Session contract treats client disappearance as closing all
// its sessions. Avoid issuing overlapping Request.Close and Session.Close
// against a backend that is still processing Start or has already crashed.
static GDBusConnection *am_private_bus(GCancellable *cancel) {
    gchar *address = g_dbus_address_get_for_bus_sync(G_BUS_TYPE_SESSION, cancel, NULL);
    if (!address) return NULL;
    GDBusConnection *bus = g_dbus_connection_new_for_address_sync(address,
        G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT | G_DBUS_CONNECTION_FLAGS_MESSAGE_BUS_CONNECTION,
        NULL, cancel, NULL);
    g_free(address);
    if (bus) g_dbus_connection_set_exit_on_close(bus, FALSE);
    return bus;
}

// Subscribe to the predictable Request path before invoking the method,
// avoiding the early-Response race. Older unpredictable handles are rejected.
static gboolean am_login_ok(am_portal *p);

// GNOME's idle ScreenShield can inhibit Mutter remote access even when
// logind LockedHint is false. Read its state only. Never deactivate the
// shield, simulate input, unlock, inhibit idle, or change display settings.
// A missing GNOME Shell on a non-GNOME desktop is not a capture restriction.
static int am_gnome_gate(int shell, int active) {
    if (shell == 0) return 1;
    if (shell != 1 || (active != 0 && active != 1)) return -1;
    return active ? 0 : 1;
}

static gboolean am_gnome_ready(am_portal *p) {
    GVariant *reply = g_dbus_connection_call_sync(p->bus, "org.freedesktop.DBus",
        "/org/freedesktop/DBus", "org.freedesktop.DBus", "NameHasOwner",
        g_variant_new("(s)", "org.gnome.Shell"), G_VARIANT_TYPE("(b)"),
        G_DBUS_CALL_FLAGS_NO_AUTO_START, 750, p->cancel, NULL);
    int shell = -1, active = -1;
    if (reply) {
        gboolean present;
        g_variant_get(reply, "(b)", &present);
        shell = present ? 1 : 0;
        g_variant_unref(reply);
    }
    if (shell == 1) {
        p->gnome_seen = TRUE;
        reply = g_dbus_connection_call_sync(p->bus, "org.gnome.ScreenSaver",
            "/org/gnome/ScreenSaver", "org.gnome.ScreenSaver", "GetActive",
            NULL, G_VARIANT_TYPE("(b)"), G_DBUS_CALL_FLAGS_NO_AUTO_START,
            750, p->cancel, NULL);
        if (reply) {
            gboolean shield;
            g_variant_get(reply, "(b)", &shield);
            active = shield ? 1 : 0;
            g_variant_unref(reply);
        }
    } else if (p->gnome_seen) {
        // Do not downgrade a disappearing GNOME Shell to another desktop.
        shell = -1;
    }
    int gate = am_gnome_gate(shell, active);
    if (gate == 1) return TRUE;
    p->diagnostic = gate == 0 ? "GNOME screen shield active; wake locally" :
        "desktop screen shield state unavailable";
    g_message("allmy capture portal screen_shield=%s select_dispatched=%d",
        gate == 0 ? "active" : "unknown", p->select_dispatched);
    return FALSE;
}

static GVariant *am_request(am_portal *p, const gchar *method,
                            const gchar *token, GVariant *parameters) {
    p->diagnostic = method;
    if (!am_alive(p) || !am_login_ok(p) || !am_gnome_ready(p) ||
        !am_alive(p) || !am_login_ok(p)) {
        g_variant_unref(g_variant_ref_sink(parameters));
        return NULL;
    }
    g_message("allmy capture portal stage=%s begin", method);
    const gchar *unique = g_dbus_connection_get_unique_name(p->bus);
    if (!unique || unique[0] != ':') {
        g_variant_unref(g_variant_ref_sink(parameters));
        return NULL;
    }
    gchar *sender = g_strdup(unique + 1);
    for (gchar *c = sender; *c; ++c) if (*c == '.') *c = '_';
    gchar *path = g_strdup_printf("/org/freedesktop/portal/desktop/request/%s/%s", sender, token);
    g_free(sender);
    am_response response = {0};
    guint sub = g_dbus_connection_signal_subscribe(p->bus, p->owner,
        "org.freedesktop.portal.Request", "Response", path, NULL,
        G_DBUS_SIGNAL_FLAGS_NONE, am_response_cb, &response, NULL);
    // Once the call is attempted its delivery is ambiguous, even on timeout.
    if (g_str_equal(method, "SelectSources")) p->select_dispatched = TRUE;
    GVariant *reply = g_dbus_connection_call_sync(p->bus, p->owner,
        AM_PORTAL_PATH, AM_CAST, method, parameters, G_VARIANT_TYPE("(o)"),
        G_DBUS_CALL_FLAGS_NONE, 3000, p->cancel, NULL);
    gboolean matched = FALSE;
    if (!reply) g_message("allmy capture portal stage=%s call_failed", method);
    if (reply) {
        const gchar *actual;
        g_variant_get(reply, "(&o)", &actual);
        matched = g_str_equal(actual, path);
        // An unexpected request handle is never followed; private bus teardown cancels it.
        g_variant_unref(reply);
    }
    gint64 deadline = g_get_monotonic_time() + 45000000;
    gint64 next_login_check = g_get_monotonic_time();
    while (matched && !response.done && am_alive(p) &&
           g_get_monotonic_time() < deadline) {
        if (g_get_monotonic_time() >= next_login_check) {
            if (!am_login_ok(p)) {
                p->closed = TRUE;
                p->diagnostic = "local graphical session ended";
                break;
            }
            next_login_check = g_get_monotonic_time() + 1000000;
        }
        g_usleep(10000);
    }
    if (p->backend_lost) p->diagnostic = "desktop portal backend disappeared";
    else if (!p->closed && matched && !response.done &&
             !g_cancellable_is_cancelled(p->cancel))
        p->diagnostic = "desktop portal response timeout";
    else if (response.done && response.code == 1)
        p->diagnostic = "screen sharing canceled by portal";
    else if (response.done && response.code != 0)
        p->diagnostic = "screen sharing denied or unavailable";
    gboolean accepted = matched && response.done && response.code == 0 &&
                        am_alive(p) && am_login_ok(p);
    g_dbus_connection_signal_unsubscribe(p->bus, sub);
    am_pump(p);
    // A matched successful Start response may carry the next permission
    // even if local cancellation raced the response. Retain it for storage
    // only; a closed or canceled session still cannot capture.
    gboolean capture_ok = accepted && am_alive(p);
    gboolean start_completed = g_str_equal(method, "Start") && matched &&
        response.done && response.code == 0 && !p->closed && !p->backend_lost &&
        g_cancellable_is_cancelled(p->cancel);
    if (!capture_ok) p->closed = TRUE;
    g_message("allmy capture portal stage=%s matched=%d response=%d code=%u closed=%d canceled=%d",
        method, matched, response.done, response.code, p->closed, g_cancellable_is_cancelled(p->cancel));
    if (!capture_ok && !start_completed) {
        if (response.results) g_variant_unref(response.results);
        response.results = NULL;
    }
    g_free(path);
    return response.results;
}

// A candidate must be an active local graphical login of this UID.
// Locked candidates still count toward ambiguity, but cannot capture.
static int am_login_classify(GVariant *props, guint32 expected_uid) {
    gboolean active = FALSE, locked = TRUE, remote = TRUE;
    const gchar *type = "";
    GVariant *user = g_variant_lookup_value(props, "User", G_VARIANT_TYPE("(uo)"));
    guint32 uid = (guint32)-1;
    const gchar *user_path = NULL;
    if (user) g_variant_get(user, "(u&o)", &uid, &user_path);
    if (user) g_variant_unref(user);
    if (!expected_uid || uid != expected_uid ||
        !g_variant_lookup(props, "Active", "b", &active) ||
        !g_variant_lookup(props, "LockedHint", "b", &locked) ||
        !g_variant_lookup(props, "Remote", "b", &remote) ||
        !g_variant_lookup(props, "Type", "&s", &type)) return -1;
    if (!active || remote || (!g_str_equal(type, "wayland") && !g_str_equal(type, "x11"))) return 0;
    return locked ? 1 : 2;
}

static int am_login_at(am_portal *p, const gchar *path) {
    if (!p->system || !path) return -1;
    GVariant *reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
        path, "org.freedesktop.DBus.Properties", "GetAll",
        g_variant_new("(s)", "org.freedesktop.login1.Session"),
        G_VARIANT_TYPE("(a{sv})"), G_DBUS_CALL_FLAGS_NO_AUTO_START,
        500, p->cancel, NULL);
    if (!reply) return -1;
    GVariant *props;
    g_variant_get(reply, "(@a{sv})", &props);
    int result = am_login_classify(props, (guint32)getuid());
    g_variant_unref(props);
    g_variant_unref(reply);
    return result;
}

// Capture never permits a locked login. Terminal has a separate, explicit
// policy permitting the same active local login while it is locked.
static gboolean am_login_permitted(int classification, gboolean allow_locked) {
    return classification == 2 || (allow_locked && classification == 1);
}

static gboolean am_login_ok(am_portal *p) {
    return am_login_permitted(am_login_at(p, p->login_session), FALSE);
}

static gboolean am_terminal_login_ok(am_portal *p) {
    return am_login_permitted(am_login_at(p, p->login_session), TRUE);
}

// GNOME may launch a GUI under the user service manager rather than a
// login session scope. Only when neither PID nor inherited session ID
// identifies a session, discover one unambiguous active local graphical login.
static gboolean am_discover_login(am_portal *p, gboolean allow_locked) {
    GVariant *reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
        "/org/freedesktop/login1", "org.freedesktop.login1.Manager",
        "ListSessions", NULL, G_VARIANT_TYPE("(a(susso))"),
        G_DBUS_CALL_FLAGS_NO_AUTO_START, 1000, p->cancel, NULL);
    if (!reply) return FALSE;
    GVariant *sessions = g_variant_get_child_value(reply, 0);
    g_variant_unref(reply);
    GVariantIter iter;
    g_variant_iter_init(&iter, sessions);
    const gchar *id, *name, *seat, *path;
    guint32 uid;
    unsigned checked = 0, candidates = 0;
    gboolean valid = TRUE;
    while (g_variant_iter_next(&iter, "(&su&s&s&o)", &id, &uid, &name, &seat, &path)) {
        if (uid != (guint32)getuid()) continue;
        if (++checked > 8 || g_cancellable_is_cancelled(p->cancel)) {
            valid = FALSE;
            break;
        }
        int classification = am_login_at(p, path);
        if (classification < 0) { valid = FALSE; break; }
        if (classification > 0) {
            if (++candidates != 1 || !am_login_permitted(classification, allow_locked) || !*seat) {
                valid = FALSE;
                break;
            }
            p->login_session = g_strdup(path);
        }
    }
    g_variant_unref(sessions);
    if (!valid || candidates != 1 || !am_login_permitted(am_login_at(p, p->login_session), allow_locked)) {
        g_clear_pointer(&p->login_session, g_free);
        return FALSE;
    }
    return TRUE;
}

static gboolean am_open_login_policy(am_portal *p, gboolean allow_locked) {
    p->diagnostic = "no eligible local graphical session";
    if (!getuid()) return FALSE;
    p->system = g_bus_get_sync(G_BUS_TYPE_SYSTEM, p->cancel, NULL);
    if (!p->system) return FALSE;
    GVariant *reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
        "/org/freedesktop/login1", "org.freedesktop.login1.Manager",
        "GetSessionByPID", g_variant_new("(u)", (guint32)getpid()),
        G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NO_AUTO_START, 500, p->cancel, NULL);
    const gchar *id = g_getenv("XDG_SESSION_ID");
    if (!reply && id && *id) {
        if (strlen(id) >= 128) return FALSE;
        reply = g_dbus_connection_call_sync(p->system, AM_LOGIN,
            "/org/freedesktop/login1", "org.freedesktop.login1.Manager",
            "GetSession", g_variant_new("(s)", id), G_VARIANT_TYPE("(o)"),
            G_DBUS_CALL_FLAGS_NO_AUTO_START, 500, p->cancel, NULL);
        if (!reply) return FALSE; // never substitute an explicit invalid session
    }
    if (!reply) return am_discover_login(p, allow_locked);
    const gchar *path;
    g_variant_get(reply, "(&o)", &path);
    p->login_session = g_strdup(path);
    g_variant_unref(reply);
    return am_login_permitted(am_login_at(p, p->login_session), allow_locked);
}

static gboolean am_open_login(am_portal *p) {
    return am_open_login_policy(p, FALSE);
}

static gboolean am_open_terminal_login(am_portal *p) {
    return am_open_login_policy(p, TRUE);
}

// Exercise the exact native session predicate without a live login bus.
static int am_test_login(guint32 expected, guint32 uid, int active, int locked,
                         int remote, const gchar *type) {
    GVariantBuilder props;
    g_variant_builder_init(&props, G_VARIANT_TYPE_VARDICT);
    g_variant_builder_add(&props, "{sv}", "User", g_variant_new("(uo)", uid, "/user"));
    if (active >= 0) g_variant_builder_add(&props, "{sv}", "Active", g_variant_new_boolean(active));
    if (locked >= 0) g_variant_builder_add(&props, "{sv}", "LockedHint", g_variant_new_boolean(locked));
    if (remote >= 0) g_variant_builder_add(&props, "{sv}", "Remote", g_variant_new_boolean(remote));
    if (type) g_variant_builder_add(&props, "{sv}", "Type", g_variant_new_string(type));
    GVariant *value = g_variant_ref_sink(g_variant_builder_end(&props));
    int result = am_login_classify(value, expected);
    g_variant_unref(value);
    return result;
}

static void am_core_error(void *data, uint32_t id, int seq, int res, const char *message) {
    (void)id; (void)seq; (void)res; (void)message;
    ((am_portal *)data)->failed = TRUE;
}

static void am_state(void *data, enum pw_stream_state old,
                     enum pw_stream_state state, const char *error) {
    (void)error;
    am_portal *p = data;
    if (state == PW_STREAM_STATE_ERROR ||
        (state == PW_STREAM_STATE_UNCONNECTED && old != PW_STREAM_STATE_UNCONNECTED))
        p->failed = TRUE;
}

static void am_format(void *data, uint32_t id, const struct spa_pod *param) {
    am_portal *p = data;
    if (id != SPA_PARAM_Format) return;
    struct spa_video_info_raw raw = {0};
    uint32_t type, subtype;
    if (!param || spa_format_parse(param, &type, &subtype) < 0 ||
        type != SPA_MEDIA_TYPE_video || subtype != SPA_MEDIA_SUBTYPE_raw ||
        spa_format_video_raw_parse(param, &raw) < 0 ||
        (raw.format != SPA_VIDEO_FORMAT_BGRA && raw.format != SPA_VIDEO_FORMAT_BGRx) ||
        !raw.size.width || raw.size.width > 3840 ||
        !raw.size.height || raw.size.height > 2160 ||
        (p->width && (p->width != raw.size.width || p->height != raw.size.height))) {
        p->failed = TRUE;
        return;
    }
    p->width = raw.size.width;
    p->height = raw.size.height;
    if (!p->latest) p->latest = g_try_malloc0((size_t)p->width * p->height * 4);
    if (!p->latest) { p->failed = TRUE; return; }
    uint8_t storage[512];
    struct spa_pod_builder b = SPA_POD_BUILDER_INIT(storage, sizeof(storage));
    const struct spa_pod *buffers = spa_pod_builder_add_object(&b,
        SPA_TYPE_OBJECT_ParamBuffers, SPA_PARAM_Buffers,
        SPA_PARAM_BUFFERS_buffers, SPA_POD_CHOICE_RANGE_Int(4, 2, 4),
        SPA_PARAM_BUFFERS_blocks, SPA_POD_Int(1),
        SPA_PARAM_BUFFERS_size, SPA_POD_CHOICE_RANGE_Int(p->width * p->height * 4, p->width * p->height * 4, (p->width * 4 + 4096) * p->height),
        SPA_PARAM_BUFFERS_stride, SPA_POD_CHOICE_RANGE_Int(p->width * 4, p->width * 4, p->width * 4 + 4096),
        SPA_PARAM_BUFFERS_dataType, SPA_POD_CHOICE_FLAGS_Int((1 << SPA_DATA_MemPtr) | (1 << SPA_DATA_MemFd)));
    if (!buffers || pw_stream_update_params(p->stream, &buffers, 1) < 0) p->failed = TRUE;
}

static void am_process(void *data) {
    am_portal *p = data;
    struct pw_buffer *b = pw_stream_dequeue_buffer(p->stream);
    if (!b) return;
    struct spa_buffer *buffer = b->buffer;
    gint64 now = g_get_monotonic_time();
    if (!p->failed && p->latest && now - p->last_frame >= 100000) {
        if (!buffer || !buffer->datas || buffer->n_datas != 1) p->failed = TRUE;
        else {
            struct spa_data *d = &buffer->datas[0];
            struct spa_chunk *chunk = d->chunk;
            // A zero-sized chunk can indicate no new frame.
            if (!chunk) p->failed = TRUE;
            else if (chunk->size) {
                if (!d->data || (d->type != SPA_DATA_MemPtr && d->type != SPA_DATA_MemFd) ||
                    (chunk->flags & SPA_CHUNK_FLAG_CORRUPTED) ||
                    !am_frame_valid(p->width, p->height, chunk->stride,
                                    chunk->offset, chunk->size, d->maxsize)) p->failed = TRUE;
                else {
                    size_t row = (size_t)p->width * 4;
                    const uint8_t *src = (const uint8_t *)d->data + chunk->offset;
                    for (uint32_t y = 0; y < p->height; ++y)
                        memcpy(p->latest + y * row, src + (size_t)y * chunk->stride, row);
                    p->last_frame = now;
                    p->fresh = TRUE;
                }
            }
        }
    }
    pw_stream_queue_buffer(p->stream, b);
}

static const struct pw_core_events am_core_events = {
    PW_VERSION_CORE_EVENTS, .error = am_core_error,
};
static const struct pw_stream_events am_stream_events = {
    PW_VERSION_STREAM_EVENTS, .state_changed = am_state,
    .param_changed = am_format, .process = am_process,
};

static gboolean am_pipewire(am_portal *p, int fd, uint32_t node) {
    static gsize initialized;
    if (g_once_init_enter(&initialized)) {
        pw_init(NULL, NULL);
        g_once_init_leave(&initialized, 1);
    }
    p->loop = pw_thread_loop_new("allmy-screencast", NULL);
    if (!p->loop) { close(fd); return FALSE; }
    p->pw_context = pw_context_new(pw_thread_loop_get_loop(p->loop), NULL, 0);
    if (!p->pw_context) { close(fd); return FALSE; }
    // The connection consumes the portal FD, including on failure.
    p->core = pw_context_connect_fd(p->pw_context, fd, NULL, 0);
    if (!p->core) return FALSE;
    pw_core_add_listener(p->core, &p->core_listener, &am_core_events, p);
    p->stream = pw_stream_new(p->core, "AllMy Remote view",
        pw_properties_new(PW_KEY_MEDIA_TYPE, "Video",
            PW_KEY_MEDIA_CATEGORY, "Capture", PW_KEY_MEDIA_ROLE, "Screen", NULL));
    if (!p->stream) return FALSE;
    pw_stream_add_listener(p->stream, &p->stream_listener, &am_stream_events, p);
    uint8_t storage[1024];
    struct spa_pod_builder b = SPA_POD_BUILDER_INIT(storage, sizeof(storage));
    const struct spa_pod *format = spa_pod_builder_add_object(&b,
        SPA_TYPE_OBJECT_Format, SPA_PARAM_EnumFormat,
        SPA_FORMAT_mediaType, SPA_POD_Id(SPA_MEDIA_TYPE_video),
        SPA_FORMAT_mediaSubtype, SPA_POD_Id(SPA_MEDIA_SUBTYPE_raw),
        SPA_FORMAT_VIDEO_format, SPA_POD_CHOICE_ENUM_Id(3, SPA_VIDEO_FORMAT_BGRx, SPA_VIDEO_FORMAT_BGRx, SPA_VIDEO_FORMAT_BGRA),
        SPA_FORMAT_VIDEO_size, SPA_POD_CHOICE_RANGE_Rectangle(&SPA_RECTANGLE(1920,1080), &SPA_RECTANGLE(1,1), &SPA_RECTANGLE(3840,2160)),
        SPA_FORMAT_VIDEO_framerate, SPA_POD_CHOICE_RANGE_Fraction(&SPA_FRACTION(10,1), &SPA_FRACTION(0,1), &SPA_FRACTION(60,1)));
    if (!format || pw_stream_connect(p->stream, PW_DIRECTION_INPUT, node,
        PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS, &format, 1) < 0)
        return FALSE;
    if (pw_thread_loop_start(p->loop) < 0) return FALSE;
    p->loop_started = TRUE;
    return TRUE;
}

static am_portal *am_portal_new(void) {
    am_portal *p = g_try_malloc0(sizeof(*p));
    if (!p) return NULL;
    p->context = g_main_context_new();
    p->cancel = g_cancellable_new();
    g_main_context_push_thread_default(p->context);
    return p;
}

static void am_portal_cancel(am_portal *p) { g_cancellable_cancel(p->cancel); }

// Capability is distinct from current lock state. It creates no session
// and reads no pixels; the actual capture path still checks the local login.
static int am_portal_capability(am_portal *p) {
    p->diagnostic = "ScreenCast portal unavailable";
    p->bus = am_private_bus(p->cancel);
    if (!p->bus) return 0;
    // Activate the service by reading its properties, then pin the unique
    // bus owner for all requests and signals.
    GVariant *reply = g_dbus_connection_call_sync(p->bus, AM_PORTAL,
        AM_PORTAL_PATH, "org.freedesktop.DBus.Properties", "Get",
        g_variant_new("(ss)", AM_CAST, "version"), G_VARIANT_TYPE("(v)"),
        G_DBUS_CALL_FLAGS_NONE, 3000, p->cancel, NULL);
    if (!reply) return 0;
    GVariant *value;
    g_variant_get(reply, "(v)", &value);
    p->portal_version = g_variant_is_of_type(value, G_VARIANT_TYPE_UINT32) ?
        g_variant_get_uint32(value) : 0;
    gboolean supported = p->portal_version >= 1;
    g_variant_unref(value);
    g_variant_unref(reply);
    if (!supported) return 0;
    reply = g_dbus_connection_call_sync(p->bus, AM_PORTAL,
        AM_PORTAL_PATH, "org.freedesktop.DBus.Properties", "Get",
        g_variant_new("(ss)", AM_CAST, "AvailableSourceTypes"), G_VARIANT_TYPE("(v)"),
        G_DBUS_CALL_FLAGS_NONE, 3000, p->cancel, NULL);
    if (!reply) return 0;
    g_variant_get(reply, "(v)", &value);
    supported = g_variant_is_of_type(value, G_VARIANT_TYPE_UINT32) &&
        (g_variant_get_uint32(value) & 1u);
    g_variant_unref(value);
    g_variant_unref(reply);
    if (!supported) return 0;
    p->diagnostic = NULL;
    return 1;
}

static int am_portal_probe(am_portal *p) {
    if (!am_open_login(p) || !am_portal_capability(p)) return 0;
    p->diagnostic = "local graphical session unavailable";
    if (!am_login_ok(p)) return 0;
    p->diagnostic = NULL;
    return 1;
}

static int am_portal_prepare(am_portal *p) {
    if (!am_portal_probe(p)) return 0;
    p->diagnostic = "screen sharing denied or unavailable";
    GVariant *reply, *value;
    reply = g_dbus_connection_call_sync(p->bus, "org.freedesktop.DBus",
        "/org/freedesktop/DBus", "org.freedesktop.DBus", "GetNameOwner",
        g_variant_new("(s)", AM_PORTAL), G_VARIANT_TYPE("(s)"),
        G_DBUS_CALL_FLAGS_NONE, 1000, p->cancel, NULL);
    if (!reply) return 0;
    const gchar *owner;
    g_variant_get(reply, "(&s)", &owner);
    p->owner = g_strdup(owner);
    g_variant_unref(reply);
    p->owner_sub = g_dbus_connection_signal_subscribe(p->bus,
        "org.freedesktop.DBus", "org.freedesktop.DBus", "NameOwnerChanged",
        "/org/freedesktop/DBus", AM_PORTAL, G_DBUS_SIGNAL_FLAGS_NONE,
        am_closed_cb, p, NULL);
    p->backend_sub = g_dbus_connection_signal_subscribe(p->bus,
        "org.freedesktop.DBus", "org.freedesktop.DBus", "NameOwnerChanged",
        "/org/freedesktop/DBus", NULL, G_DBUS_SIGNAL_FLAGS_NONE,
        am_backend_cb, p, NULL);

    GVariantBuilder options;
    gchar *token = am_token(), *session_token = am_token();
    const gchar *unique = g_dbus_connection_get_unique_name(p->bus);
    if (!unique || unique[0] != ':') { g_free(token); g_free(session_token); return 0; }
    gchar *sender = g_strdup(unique + 1);
    for (gchar *c = sender; *c; ++c) if (*c == '.') *c = '_';
    p->session = g_strdup_printf("/org/freedesktop/portal/desktop/session/%s/%s", sender, session_token);
    g_free(sender);
    p->closed_sub = g_dbus_connection_signal_subscribe(p->bus, p->owner,
        "org.freedesktop.portal.Session", "Closed", p->session, NULL,
        G_DBUS_SIGNAL_FLAGS_NONE, am_closed_cb, p, NULL);
    g_variant_builder_init(&options, G_VARIANT_TYPE_VARDICT);
    g_variant_builder_add(&options, "{sv}", "handle_token", g_variant_new_string(token));
    g_variant_builder_add(&options, "{sv}", "session_handle_token", g_variant_new_string(session_token));
    GVariant *results = am_request(p, "CreateSession", token, g_variant_new("(a{sv})", &options));
    g_free(token);
    g_free(session_token);
    if (!results) return 0;
    value = g_variant_lookup_value(results, "session_handle", NULL);
    gboolean matched = FALSE;
    if (value && (g_variant_is_of_type(value, G_VARIANT_TYPE_STRING) ||
                  g_variant_is_of_type(value, G_VARIANT_TYPE_OBJECT_PATH))) {
        const gchar *path = g_variant_get_string(value, NULL);
        matched = g_str_equal(path, p->session);
    }
    if (value) g_variant_unref(value);
    g_variant_unref(results);
    if (!matched || !am_alive(p) || !am_login_ok(p) ||
        !am_gnome_ready(p) || !am_alive(p) || !am_login_ok(p)) return 0;
    return 1;
}

static int am_portal_start(am_portal *p, const gchar *restore, int persist) {
    GVariantBuilder options;
    GVariant *results;
    gchar *token = am_token();
    g_variant_builder_init(&options, G_VARIANT_TYPE_VARDICT);
    g_variant_builder_add(&options, "{sv}", "handle_token", g_variant_new_string(token));
    g_variant_builder_add(&options, "{sv}", "types", g_variant_new_uint32(1));
    g_variant_builder_add(&options, "{sv}", "multiple", g_variant_new_boolean(FALSE));
    // Persistence was added in ScreenCast v4. Older portals still support
    // explicitly authorized capture, but cannot restore a prior selection.
    persist = persist && p->portal_version >= 4;
    if (p->portal_version >= 4)
        g_variant_builder_add(&options, "{sv}", "persist_mode", g_variant_new_uint32(persist ? 2 : 0));
    if (persist && restore && *restore)
        g_variant_builder_add(&options, "{sv}", "restore_token", g_variant_new_string(restore));
    g_message("allmy capture portal persist=%d restore_present=%d", persist, restore && *restore);
    results = am_request(p, "SelectSources", token, g_variant_new("(oa{sv})", p->session, &options));
    g_free(token);
    if (!results) return 0;
    g_variant_unref(results);

    token = am_token();
    g_variant_builder_init(&options, G_VARIANT_TYPE_VARDICT);
    g_variant_builder_add(&options, "{sv}", "handle_token", g_variant_new_string(token));
    results = am_request(p, "Start", token, g_variant_new("(osa{sv})", p->session, "", &options));
    g_free(token);
    if (!results) return 0;
    GVariant *streams = g_variant_lookup_value(results, "streams", G_VARIANT_TYPE("a(ua{sv})"));
    uint32_t node = 0;
    gboolean valid = FALSE;
    if (streams && g_variant_n_children(streams) == 1) {
        GVariant *props;
        g_variant_get_child(streams, 0, "(u@a{sv})", &node, &props);
        uint32_t source = 1;
        if (g_variant_lookup(props, "source_type", "u", &source) && source != 1) source = 0;
        valid = node != 0 && node != PW_ID_ANY && source == 1;
        g_variant_unref(props);
    }
    if (streams) g_variant_unref(streams);
    if (valid && persist) {
        const gchar *next = NULL;
        if (g_variant_lookup(results, "restore_token", "&s", &next) && next && *next && strlen(next) <= 4096)
            p->restore_token = g_strdup(next);
        g_message("allmy capture portal restore_granted=%d", p->restore_token != NULL);
    }
    g_variant_unref(results);
    if (!valid || !am_alive(p) || !am_login_ok(p)) return 0;
    p->node = node;
    return 1;
}

static int am_portal_connect(am_portal *p) {
    if (!am_alive(p) || !am_login_ok(p) || !p->node) return 0;
    GVariantBuilder options;
    GVariant *reply;
    p->diagnostic = "OpenPipeWireRemote";
    g_message("allmy capture portal stage=OpenPipeWireRemote begin");
    GUnixFDList *fds = NULL;
    g_variant_builder_init(&options, G_VARIANT_TYPE_VARDICT);
    reply = g_dbus_connection_call_with_unix_fd_list_sync(p->bus, p->owner,
        AM_PORTAL_PATH, AM_CAST, "OpenPipeWireRemote",
        g_variant_new("(oa{sv})", p->session, &options), G_VARIANT_TYPE("(h)"),
        G_DBUS_CALL_FLAGS_NONE, 3000, NULL, &fds, p->cancel, NULL);
    int fd = -1;
    if (reply && fds) {
        gint32 index;
        g_variant_get(reply, "(h)", &index);
        fd = g_unix_fd_list_get(fds, index, NULL);
    }
    if (reply) g_variant_unref(reply);
    if (fds) g_object_unref(fds);
    g_message("allmy capture portal stage=OpenPipeWireRemote result=%d", fd >= 0);
    if (fd < 0) return 0;
    if (!am_alive(p)) { close(fd); return 0; }
    p->diagnostic = "PipeWire capture unavailable";
    int connected = am_pipewire(p, fd, p->node);
    g_message("allmy capture portal stage=PipeWire result=%d", connected);
    return connected;
}

// Only the Go capture thread accesses snapshot. The PipeWire callback
// owns latest under the thread loop lock. No native pointer escapes a call.
static int am_portal_next(am_portal *p, uint8_t **data, uint32_t *w, uint32_t *h) {
    if (!p->loop_started || !am_alive(p) || !am_login_ok(p)) return -1;
    pw_thread_loop_lock(p->loop);
    int n = 0;
    if (p->failed) n = -1;
    else if (p->fresh && p->latest) {
        n = (int)(p->width * p->height * 4);
        if (!p->snapshot) p->snapshot = g_try_malloc0(n);
        if (!p->snapshot) n = -1;
        else {
            memcpy(p->snapshot, p->latest, n);
            p->fresh = FALSE;
            *data = p->snapshot;
            *w = p->width;
            *h = p->height;
        }
    }
    pw_thread_loop_unlock(p->loop);
    if (!am_alive(p)) return -1;
    return n;
}

static void am_portal_free(am_portal *p) {
    if (p->loop_started) pw_thread_loop_stop(p->loop);
    if (p->stream) pw_stream_destroy(p->stream);
    if (p->core) pw_core_disconnect(p->core);
    if (p->pw_context) pw_context_destroy(p->pw_context);
    if (p->loop) pw_thread_loop_destroy(p->loop);
    // Disconnect the isolated client once, including an incomplete Start.
    if (p->closed_sub) g_dbus_connection_signal_unsubscribe(p->bus, p->closed_sub);
    if (p->owner_sub) g_dbus_connection_signal_unsubscribe(p->bus, p->owner_sub);
    if (p->backend_sub) g_dbus_connection_signal_unsubscribe(p->bus, p->backend_sub);
    am_pump(p);
    if (p->bus) {
        g_dbus_connection_close_sync(p->bus, NULL, NULL);
        am_pump(p);
        g_object_unref(p->bus);
    }
    if (p->system) g_object_unref(p->system);
    g_free(p->session);
    g_free(p->login_session);
    g_free(p->owner);
    if (p->restore_token) am_wipe_free((uint8_t *)p->restore_token, strlen(p->restore_token));
    am_wipe_free(p->latest, (size_t)p->width * p->height * 4);
    am_wipe_free(p->snapshot, (size_t)p->width * p->height * 4);
    g_object_unref(p->cancel);
    g_main_context_pop_thread_default(p->context);
    g_main_context_unref(p->context);
    g_free(p);
}
#endif
