#ifndef ALLMY_DESKTOP_LINUX_H
#define ALLMY_DESKTOP_LINUX_H
#include <gtk/gtk.h>
#include <gio/gio.h>
#include <libayatana-appindicator/app-indicator.h>
#include <stdint.h>
#include <stdlib.h>

enum { ACTION_PAIR=1, ACTION_CONNECT, ACTION_DISCONNECT, ACTION_UNPAIR,
    ACTION_STARTUP, ACTION_THEME, ACTION_HIDE, ACTION_SHOW, ACTION_EXIT,
    ACTION_RELOAD, ACTION_SYSTEM_THEME, ACTION_REMOTE_APPROVE, ACTION_REMOTE_STOP };
static GtkWidget *window, *logo, *status, *server_entry, *grant_entry;
static GtkWidget *pair_button, *connect_button, *disconnect_button, *unpair_button;
static GtkWidget *startup, *theme, *hide_button, *reload_button;
static GtkWidget *menu_connect, *menu_disconnect;
static GtkWidget *remote_window, *remote_label, *remote_code, *remote_approve, *remote_stop;
static AppIndicator *indicator;
static GSettings *system_settings;
static GQueue actions = G_QUEUE_INIT;
static guint watcher_id;
static gboolean watcher_present, indicator_connected, updating, initial_dark;
static GdkPixbuf *light_logo, *dark_logo;

static void queue_action(int action) {
    if (!updating) g_queue_push_tail(&actions, GINT_TO_POINTER(action));
}
static void clicked(GtkWidget *widget, gpointer action) {
    (void)widget;
    queue_action(GPOINTER_TO_INT(action));
}
static void system_theme_changed(GSettings *settings, gchar *key, gpointer data) {
    (void)settings; (void)key; (void)data;
    queue_action(ACTION_SYSTEM_THEME);
}
static gboolean close_window(GtkWidget *widget, GdkEvent *event, gpointer data) {
    (void)widget; (void)event; (void)data;
    queue_action(ACTION_EXIT);
    return TRUE;
}
static gboolean tray_ready(void) {
    return watcher_present && indicator_connected;
}
static void update_tray(void) {
    gboolean ready = tray_ready();
    gtk_widget_set_sensitive(hide_button, ready);
    if (!ready && !gtk_widget_get_visible(window)) {
        gtk_widget_show_all(window);
        gtk_window_present(GTK_WINDOW(window));
    }
}
static void watcher_appeared(GDBusConnection *connection, const gchar *name, const gchar *owner, gpointer data) {
    (void)connection; (void)name; (void)owner; (void)data;
    watcher_present = TRUE;
    update_tray();
}
static void watcher_vanished(GDBusConnection *connection, const gchar *name, gpointer data) {
    (void)connection; (void)name; (void)data;
    watcher_present = FALSE;
    update_tray();
}
static void indicator_connection(AppIndicator *item, gboolean connected, gpointer data) {
    (void)item; (void)data;
    indicator_connected = connected;
    update_tray();
}
static GtkWidget *add_button(GtkWidget *box, const char *label, int action) {
    GtkWidget *button = gtk_button_new_with_label(label);
    gtk_box_pack_start(GTK_BOX(box), button, FALSE, FALSE, 0);
    g_signal_connect(button, "clicked", G_CALLBACK(clicked), GINT_TO_POINTER(action));
    return button;
}
static GtkWidget *add_menu(GtkWidget *menu, const char *label, int action) {
    GtkWidget *item = gtk_menu_item_new_with_label(label);
    gtk_menu_shell_append(GTK_MENU_SHELL(menu), item);
    g_signal_connect(item, "activate", G_CALLBACK(clicked), GINT_TO_POINTER(action));
    return item;
}
static void add_label(GtkWidget *box, const char *value) {
    GtkWidget *label = gtk_label_new(value);
    gtk_label_set_xalign(GTK_LABEL(label), 0.0);
    gtk_box_pack_start(GTK_BOX(box), label, FALSE, FALSE, 0);
}
static GdkPixbuf *load_logo(const unsigned char *data, size_t size) {
    GdkPixbufLoader *loader = gdk_pixbuf_loader_new();
    GdkPixbuf *scaled = NULL;
    if (gdk_pixbuf_loader_write(loader, data, size, NULL) &&
        gdk_pixbuf_loader_close(loader, NULL)) {
        GdkPixbuf *pixbuf = gdk_pixbuf_loader_get_pixbuf(loader);
        if (pixbuf && gdk_pixbuf_get_width(pixbuf) > 0) {
            int height = 320 * gdk_pixbuf_get_height(pixbuf) / gdk_pixbuf_get_width(pixbuf);
            scaled = gdk_pixbuf_scale_simple(pixbuf, 320, MAX(height, 1), GDK_INTERP_BILINEAR);
        }
    }
    g_object_unref(loader);
    return scaled;
}
static int desktop_init(const unsigned char *light, size_t light_size,
                        const unsigned char *dark, size_t dark_size) {
    if (!gtk_init_check(NULL, NULL)) return 0;
    window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(window), "AllMy Remote");
    gtk_window_set_default_size(GTK_WINDOW(window), 420, 475);
    gtk_window_set_icon_name(GTK_WINDOW(window), "computer");
    g_signal_connect(window, "delete-event", G_CALLBACK(close_window), NULL);
    GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_container_set_border_width(GTK_CONTAINER(box), 20);
    gtk_container_add(GTK_CONTAINER(window), box);
    light_logo = load_logo(light, light_size);
    dark_logo = load_logo(dark, dark_size);
    logo = gtk_image_new_from_pixbuf(light_logo);
    gtk_box_pack_start(GTK_BOX(box), logo, FALSE, FALSE, 8);
    if (!light_logo) add_label(box, "AllMy Remote");
    add_label(box, "Linux native agent");
    status = gtk_label_new("Loading protected enrollment…");
    gtk_label_set_xalign(GTK_LABEL(status), 0.0);
    gtk_label_set_line_wrap(GTK_LABEL(status), TRUE);
    gtk_box_pack_start(GTK_BOX(box), status, FALSE, FALSE, 4);
    add_label(box, "HTTPS server origin");
    server_entry = gtk_entry_new();
    gtk_entry_set_max_length(GTK_ENTRY(server_entry), 512);
    gtk_entry_set_placeholder_text(GTK_ENTRY(server_entry), "https://remote.example.com");
    gtk_box_pack_start(GTK_BOX(box), server_entry, FALSE, FALSE, 0);
    add_label(box, "One-time enrollment grant");
    grant_entry = gtk_entry_new();
    gtk_entry_set_visibility(GTK_ENTRY(grant_entry), FALSE);
    gtk_entry_set_max_length(GTK_ENTRY(grant_entry), 128);
    gtk_entry_set_input_purpose(GTK_ENTRY(grant_entry), GTK_INPUT_PURPOSE_PASSWORD);
    gtk_box_pack_start(GTK_BOX(box), grant_entry, FALSE, FALSE, 0);
    pair_button = add_button(box, "Pair device", ACTION_PAIR);
    reload_button = add_button(box, "Retry keyring access", ACTION_RELOAD);
    GtkWidget *row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), row, FALSE, FALSE, 0);
    connect_button = add_button(row, "Connect", ACTION_CONNECT);
    disconnect_button = add_button(row, "Disconnect", ACTION_DISCONNECT);
    unpair_button = add_button(row, "Unpair", ACTION_UNPAIR);
    gtk_box_pack_start(GTK_BOX(box), gtk_separator_new(GTK_ORIENTATION_HORIZONTAL), FALSE, FALSE, 5);
    startup = gtk_check_button_new_with_label("Start with Linux (current user)");
    gtk_box_pack_start(GTK_BOX(box), startup, FALSE, FALSE, 0);
    g_signal_connect(startup, "toggled", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_STARTUP));
    add_label(box, "Appearance");
    theme = gtk_combo_box_text_new();
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "light", "Light");
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "auto", "Auto");
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "dark", "Dark");
    gtk_box_pack_start(GTK_BOX(box), theme, FALSE, FALSE, 0);
    g_signal_connect(theme, "changed", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_THEME));
    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), footer, FALSE, FALSE, 0);
    hide_button = add_button(footer, "Hide to tray", ACTION_HIDE);
    add_button(footer, "Exit", ACTION_EXIT);
    gtk_widget_set_sensitive(hide_button, FALSE);

    g_object_get(gtk_settings_get_default(), "gtk-application-prefer-dark-theme", &initial_dark, NULL);
    GSettingsSchemaSource *source = g_settings_schema_source_get_default();
    GSettingsSchema *schema = source ? g_settings_schema_source_lookup(source, "org.gnome.desktop.interface", TRUE) : NULL;
    if (schema) {
        if (g_settings_schema_has_key(schema, "color-scheme")) {
            system_settings = g_settings_new_full(schema, NULL, NULL);
            g_signal_connect(system_settings, "changed::color-scheme", G_CALLBACK(system_theme_changed), NULL);
        }
        g_settings_schema_unref(schema);
    }
    GtkWidget *menu = gtk_menu_new();
    add_menu(menu, "Show AllMy Remote", ACTION_SHOW);
    menu_connect = add_menu(menu, "Connect", ACTION_CONNECT);
    menu_disconnect = add_menu(menu, "Disconnect", ACTION_DISCONNECT);
    add_menu(menu, "Exit", ACTION_EXIT);
    gtk_widget_show_all(menu);
    indicator = app_indicator_new("allmy-remote", "computer", APP_INDICATOR_CATEGORY_APPLICATION_STATUS);
    if (indicator) {
        g_signal_connect(indicator, "connection-changed", G_CALLBACK(indicator_connection), NULL);
        app_indicator_set_menu(indicator, GTK_MENU(menu));
        app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ACTIVE);
        watcher_id = g_bus_watch_name(G_BUS_TYPE_SESSION, "org.kde.StatusNotifierWatcher",
            G_BUS_NAME_WATCHER_FLAGS_NONE, watcher_appeared, watcher_vanished, NULL, NULL);
    }
    gtk_widget_show_all(window);
    return 1;
}
static void desktop_set_status(const char *message) {
    gtk_label_set_text(GTK_LABEL(status), message);
}
static void desktop_set_keyring_action(const char *label) {
    gtk_button_set_label(GTK_BUTTON(reload_button), label);
}
static void desktop_set_state(int ready, int paired, int busy, int connected) {
    gtk_widget_set_sensitive(server_entry, ready && !paired && !busy);
    gtk_widget_set_sensitive(grant_entry, ready && !paired && !busy);
    gtk_widget_set_sensitive(pair_button, ready && !paired && !busy);
    gtk_widget_set_sensitive(reload_button, !ready && !busy);
    gtk_widget_set_sensitive(connect_button, ready && paired && !busy);
    gtk_widget_set_sensitive(disconnect_button, connected);
    gtk_widget_set_sensitive(unpair_button, ready && paired && !busy);
    gtk_widget_set_sensitive(startup, ready && paired && !busy);
    gtk_widget_set_sensitive(menu_connect, ready && paired && !busy);
    gtk_widget_set_sensitive(menu_disconnect, connected);
}
static void desktop_set_server(const char *origin) {
    gtk_entry_set_text(GTK_ENTRY(server_entry), origin);
}
static const char *desktop_server(void) { return gtk_entry_get_text(GTK_ENTRY(server_entry)); }
static const char *desktop_grant(void) { return gtk_entry_get_text(GTK_ENTRY(grant_entry)); }
static void desktop_clear_grant(void) { gtk_entry_set_text(GTK_ENTRY(grant_entry), ""); }
static void desktop_set_startup(int enabled) {
    updating = TRUE;
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(startup), enabled);
    updating = FALSE;
}
static int desktop_startup(void) { return gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(startup)); }
static const char *desktop_theme(void) { return gtk_combo_box_get_active_id(GTK_COMBO_BOX(theme)); }
static void desktop_apply_theme(const char *mode) {
    gboolean dark = g_strcmp0(mode, "dark") == 0;
    if (g_strcmp0(mode, "auto") == 0) {
        dark = initial_dark;
        if (system_settings) {
            gchar *scheme = g_settings_get_string(system_settings, "color-scheme");
            if (g_strcmp0(scheme, "prefer-dark") == 0) dark = TRUE;
            if (g_strcmp0(scheme, "prefer-light") == 0) dark = FALSE;
            g_free(scheme);
        }
    }
    updating = TRUE;
    gtk_combo_box_set_active_id(GTK_COMBO_BOX(theme), mode);
    updating = FALSE;
    g_object_set(gtk_settings_get_default(), "gtk-application-prefer-dark-theme", dark, NULL);
    gtk_image_set_from_pixbuf(GTK_IMAGE(logo), dark && dark_logo ? dark_logo : light_logo);
}
static int desktop_confirm_unpair(void) {
    GtkWidget *dialog = gtk_message_dialog_new(GTK_WINDOW(window), GTK_DIALOG_MODAL,
        GTK_MESSAGE_WARNING, GTK_BUTTONS_OK_CANCEL,
        "Remove the local enrollment and disable startup? Revoke the device in the dashboard too.");
    int response = gtk_dialog_run(GTK_DIALOG(dialog));
    gtk_widget_destroy(dialog);
    return response == GTK_RESPONSE_OK;
}
static int desktop_hide(void) {
    if (!tray_ready()) return 0;
    gtk_widget_hide(window);
    return 1;
}
static void desktop_show(void) {
    gtk_widget_show_all(window);
    gtk_window_present(GTK_WINDOW(window));
}
static int desktop_next_action(void) {
    return GPOINTER_TO_INT(g_queue_pop_head(&actions));
}
static void desktop_wait(void) { g_main_context_iteration(NULL, TRUE); }
static void desktop_wake(void) { g_main_context_wakeup(g_main_context_default()); }
// This independent window stays visible throughout consent and sharing.
// Wayland compositors may ignore keep-above; native portal sharing indicators
// remain authoritative as well. Hiding, minimizing or closing is a Stop.
static gboolean remote_delete(GtkWidget *widget, GdkEvent *event, gpointer data) {
    (void)widget; (void)event; (void)data;
    queue_action(ACTION_REMOTE_STOP);
    return TRUE;
}
static gboolean remote_state(GtkWidget *widget, GdkEventWindowState *event, gpointer data) {
    (void)widget; (void)data;
    if (remote_window && (event->new_window_state & (GDK_WINDOW_STATE_ICONIFIED | GDK_WINDOW_STATE_WITHDRAWN)))
        queue_action(ACTION_REMOTE_STOP);
    return FALSE;
}
static void remote_unmap(GtkWidget *widget, gpointer data) {
    (void)widget; (void)data;
    if (remote_window) queue_action(ACTION_REMOTE_STOP);
}
static int desktop_remote_open(const char *code) {
    if (remote_window) return 0;
    remote_window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(remote_window), "AllMy Remote - view request");
    gtk_window_set_keep_above(GTK_WINDOW(remote_window), TRUE);
    gtk_window_set_resizable(GTK_WINDOW(remote_window), FALSE);
    gtk_window_set_deletable(GTK_WINDOW(remote_window), TRUE);
    g_signal_connect(remote_window, "delete-event", G_CALLBACK(remote_delete), NULL);
    g_signal_connect(remote_window, "window-state-event", G_CALLBACK(remote_state), NULL);
    g_signal_connect(remote_window, "unmap", G_CALLBACK(remote_unmap), NULL);
    GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_container_set_border_width(GTK_CONTAINER(box), 20);
    gtk_container_add(GTK_CONTAINER(remote_window), box);
    remote_label = gtk_label_new("An authenticated operator requests a view-only session.\nShare the code only with the intended viewer.\nSelect one monitor in the system dialog after approval.");
    gtk_label_set_line_wrap(GTK_LABEL(remote_label), TRUE);
    gtk_box_pack_start(GTK_BOX(box), remote_label, FALSE, FALSE, 0);
    remote_code = gtk_label_new(code);
    gtk_box_pack_start(GTK_BOX(box), remote_code, FALSE, FALSE, 0);
    remote_approve = add_button(box, "Approve view", ACTION_REMOTE_APPROVE);
    remote_stop = add_button(box, "Deny", ACTION_REMOTE_STOP);
    gtk_widget_set_can_default(remote_stop, TRUE);
    gtk_widget_grab_default(remote_stop);
    gtk_widget_show_all(remote_window);
    gtk_widget_grab_focus(remote_stop);
    gtk_window_present(GTK_WINDOW(remote_window));
    return gtk_widget_get_mapped(remote_window);
}
static int desktop_remote_accept(void) {
    if (!remote_window || !gtk_widget_get_mapped(remote_window)) return 0;
    gtk_label_set_text(GTK_LABEL(remote_code), "");
    gtk_label_set_text(GTK_LABEL(remote_label), "Remote view authorized. Waiting for viewer proof / system screen selection.\nStop to end screen sharing at any time.");
    gtk_widget_hide(remote_approve);
    gtk_button_set_label(GTK_BUTTON(remote_stop), "Stop sharing");
    gtk_window_set_title(GTK_WINDOW(remote_window), "AllMy Remote - STOP sharing");
    gtk_widget_grab_focus(remote_stop);
    return 1;
}
static void desktop_remote_close(void) {
    if (!remote_window) return;
    GtkWidget *old = remote_window;
    remote_window = NULL;
    gtk_label_set_text(GTK_LABEL(remote_code), "");
    gtk_widget_destroy(old);
    remote_label = remote_code = remote_approve = remote_stop = NULL;
}
static void desktop_destroy(void) {
    desktop_remote_close();
    if (watcher_id) { g_bus_unwatch_name(watcher_id); watcher_id = 0; }
    if (indicator) {
        g_signal_handlers_disconnect_by_func(indicator, indicator_connection, NULL);
        app_indicator_set_status(indicator, APP_INDICATOR_STATUS_PASSIVE);
        g_object_unref(indicator);
        indicator = NULL;
    }
    if (system_settings) { g_object_unref(system_settings); system_settings = NULL; }
    if (window) { gtk_widget_destroy(window); window = NULL; }
    if (light_logo) { g_object_unref(light_logo); light_logo = NULL; }
    if (dark_logo) { g_object_unref(dark_logo); dark_logo = NULL; }
    g_queue_clear(&actions);
}
#endif
