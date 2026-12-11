#ifndef ALLMY_READY_LINUX_H
#define ALLMY_READY_LINUX_H
#include "portal_linux.h"

#define AM_SM "org.gnome.SessionManager"
#define AM_SM_PATH "/org/gnome/SessionManager"
#define AM_DISPLAY "org.gnome.Mutter.DisplayConfig"
#define AM_DISPLAY_PATH "/org/gnome/Mutter/DisplayConfig"
#define AM_IDLE "org.gnome.Mutter.IdleMonitor"
#define AM_IDLE_PATH "/org/gnome/Mutter/IdleMonitor/Core"
#define AM_READY_APP "com.allmy.Remote"

typedef struct {
    am_portal *p;
    gchar *manager, *display, *idle, *shell;
    GSettings *settings;
    guint32 cookie;
    gboolean inhibited, owned_off;
} am_ready;

static gchar *am_ready_owner(am_ready *r, const char *name) {
    GVariant *v = g_dbus_connection_call_sync(r->p->bus, "org.freedesktop.DBus",
        "/org/freedesktop/DBus", "org.freedesktop.DBus", "GetNameOwner",
        g_variant_new("(s)", name), G_VARIANT_TYPE("(s)"),
        G_DBUS_CALL_FLAGS_NO_AUTO_START, 750, NULL, NULL);
    gchar *owner = NULL;
    if (v) { g_variant_get(v, "(s)", &owner); g_variant_unref(v); }
    return owner;
}
static gboolean am_ready_same(am_ready *r, const char *name, const char *expected) {
    gchar *actual = am_ready_owner(r, name);
    gboolean same = actual && expected && g_str_equal(actual, expected);
    g_free(actual);
    return same;
}
static GVariant *am_ready_call(am_ready *r, const char *owner, const char *path,
                              const char *iface, const char *method,
                              GVariant *args, const GVariantType *type) {
    return g_dbus_connection_call_sync(r->p->bus, owner, path, iface, method,
        args, type, G_DBUS_CALL_FLAGS_NO_AUTO_START, 750, NULL, NULL);
}
// The pinned local Wayland login and all relevant service owners must
// remain valid. ScreenShield is read only: never deactivate it.
static gboolean am_ready_guard(am_ready *r) {
    return am_login_ok(r->p) && am_ready_same(r, AM_SM, r->manager) &&
        am_ready_same(r, AM_DISPLAY, r->display) &&
        am_ready_same(r, AM_IDLE, r->idle) &&
        am_ready_same(r, "org.gnome.Shell", r->shell) &&
        am_gnome_ready(r->p) && am_login_ok(r->p);
}
static int am_ready_power(am_ready *r) {
    GVariant *reply = am_ready_call(r, r->display, AM_DISPLAY_PATH,
        "org.freedesktop.DBus.Properties", "Get",
        g_variant_new("(ss)", AM_DISPLAY, "PowerSaveMode"), G_VARIANT_TYPE("(v)"));
    int mode = -1;
    if (reply) {
        GVariant *value;
        g_variant_get(reply, "(v)", &value);
        if (g_variant_is_of_type(value, G_VARIANT_TYPE_INT32)) mode = g_variant_get_int32(value);
        g_variant_unref(value); g_variant_unref(reply);
    }
    return mode;
}
// A display already off for another reason is not ours to wake. Only
// restore an Off transition initiated by this controller, on the same
// unlocked session and service owner. Unknown values are never overridden.
static gboolean am_ready_set_power(am_ready *r, int mode) {
    if (!am_ready_guard(r)) return FALSE;
    int old = am_ready_power(r);
    if (mode == 3) {
        if (old != 0 || r->owned_off) return FALSE;
        // A dispatched call may succeed despite a lost reply.
        r->owned_off = TRUE;
    } else if (mode == 0) {
        if (!r->owned_off) return FALSE;
        if (old == 0) { r->owned_off = FALSE; return TRUE; }
        if (old != 3) return FALSE;
    } else return FALSE;
    // Check the login and shield once more immediately before the write.
    if (!am_ready_guard(r)) return FALSE;
    GVariant *reply = am_ready_call(r, r->display, AM_DISPLAY_PATH,
        "org.freedesktop.DBus.Properties", "Set",
        g_variant_new("(ssv)", AM_DISPLAY, "PowerSaveMode", g_variant_new_int32(mode)),
        G_VARIANT_TYPE_UNIT);
    if (reply) g_variant_unref(reply);
    int observed = am_ready_power(r);
    if (observed == 0) r->owned_off = FALSE;
    return observed == mode && am_ready_guard(r);
}
static void am_ready_free(am_ready *r) {
    if (!r) return;
    if (r->owned_off) (void)am_ready_set_power(r, 0);
    if (r->inhibited && r->manager && r->p->bus) {
        GVariant *v = am_ready_call(r, r->manager, AM_SM_PATH, AM_SM,
            "Uninhibit", g_variant_new("(u)", r->cookie), G_VARIANT_TYPE_UNIT);
        if (v) g_variant_unref(v);
    }
    // Private bus closure also releases a successful but unacknowledged inhibit.
    if (r->settings) g_object_unref(r->settings);
    g_free(r->manager); g_free(r->display); g_free(r->idle); g_free(r->shell);
    am_portal_free(r->p);
    g_free(r);
}
static am_ready *am_ready_new(void) {
    if (g_strcmp0(g_getenv("XDG_SESSION_TYPE"), "wayland") != 0) return NULL;
    am_ready *r = g_new0(am_ready, 1);
    r->p = am_portal_new();
    if (!r->p) { g_free(r); return NULL; }
    if (!am_open_login(r->p)) goto fail;
    GVariant *type = g_dbus_connection_call_sync(r->p->system, AM_LOGIN,
        r->p->login_session, "org.freedesktop.DBus.Properties", "Get",
        g_variant_new("(ss)", "org.freedesktop.login1.Session", "Type"),
        G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NO_AUTO_START, 500, NULL, NULL);
    gboolean wayland = FALSE;
    if (type) {
        GVariant *value;
        g_variant_get(type, "(v)", &value);
        wayland = g_variant_is_of_type(value, G_VARIANT_TYPE_STRING) &&
            g_str_equal(g_variant_get_string(value, NULL), "wayland");
        g_variant_unref(value); g_variant_unref(type);
    }
    if (!wayland) goto fail;
    r->p->bus = am_private_bus(r->p->cancel);
    if (!r->p->bus) goto fail;
    r->manager = am_ready_owner(r, AM_SM);
    r->display = am_ready_owner(r, AM_DISPLAY);
    r->idle = am_ready_owner(r, AM_IDLE);
    r->shell = am_ready_owner(r, "org.gnome.Shell");
    if (!r->manager || !r->display || !r->idle || !r->shell) goto fail;
    r->p->gnome_seen = TRUE;
    if (!am_ready_guard(r) || am_ready_power(r) != 0) goto fail;
    GSettingsSchemaSource *source = g_settings_schema_source_get_default();
    GSettingsSchema *schema = source ? g_settings_schema_source_lookup(source,
        "org.gnome.desktop.session", TRUE) : NULL;
    if (!schema) goto fail;
    if (g_settings_schema_has_key(schema, "idle-delay"))
        r->settings = g_settings_new_full(schema, NULL, NULL);
    g_settings_schema_unref(schema);
    if (!r->settings) goto fail;
    // Idle only. Never inhibit logout, switch-user, suspend or manual lock.
    GVariant *reply = am_ready_call(r, r->manager, AM_SM_PATH, AM_SM,
        "Inhibit", g_variant_new("(susu)", AM_READY_APP, 0u,
        "Remote Ready Mode (automatic idle lock disabled)", 8u), G_VARIANT_TYPE("(u)"));
    if (!reply) goto fail;
    g_variant_get(reply, "(u)", &r->cookie);
    g_variant_unref(reply);
    r->inhibited = TRUE;
    if (!am_ready_guard(r)) goto fail;
    return r;
fail:
    am_ready_free(r);
    return NULL;
}
// Respect other applications' inhibitors, even if they inhibit a different
// action. A missing/unknown inhibitor list must not trigger display sleep.
static gboolean am_ready_only_inhibitor(am_ready *r) {
    GVariant *reply = am_ready_call(r, r->manager, AM_SM_PATH, AM_SM,
        "GetInhibitors", NULL, G_VARIANT_TYPE("(ao)"));
    if (!reply) return FALSE;
    GVariant *paths = g_variant_get_child_value(reply, 0);
    gboolean only = FALSE;
    if (g_variant_n_children(paths) == 1) {
        const gchar *path;
        g_variant_get_child(paths, 0, "&o", &path);
        GVariant *app = am_ready_call(r, r->manager, path, AM_SM ".Inhibitor",
            "GetAppId", NULL, G_VARIANT_TYPE("(s)"));
        if (app) {
            const gchar *id;
            g_variant_get(app, "(&s)", &id);
            only = g_str_equal(id, AM_READY_APP);
            g_variant_unref(app);
        }
    }
    g_variant_unref(paths); g_variant_unref(reply);
    return only;
}
static int am_ready_sample(am_ready *r, int *power, guint64 *idle, guint32 *delay, int *can_sleep) {
    if (!am_ready_guard(r)) return 0;
    *power = am_ready_power(r);
    if (*power != 0 && *power != 3) return 0;
    if (*power == 0) r->owned_off = FALSE;
    if (*power == 3 && !r->owned_off) return 0;
    GVariant *reply = am_ready_call(r, r->idle, AM_IDLE_PATH, AM_IDLE,
        "GetIdletime", NULL, G_VARIANT_TYPE("(t)"));
    if (!reply) return 0;
    g_variant_get(reply, "(t)", idle);
    g_variant_unref(reply);
    *delay = g_settings_get_uint(r->settings, "idle-delay");
    *can_sleep = am_ready_only_inhibitor(r);
    return am_ready_guard(r);
}
#endif
