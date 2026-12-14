#ifndef ALLMY_DESKTOP_LINUX_H
#define ALLMY_DESKTOP_LINUX_H
#include <gtk/gtk.h>
#include <gio/gio.h>
#include <libayatana-appindicator/app-indicator.h>
#include <stdint.h>
#include <stdlib.h>

enum { ACTION_PAIR=1, ACTION_CONNECT, ACTION_DISCONNECT, ACTION_UNPAIR,
    ACTION_STARTUP, ACTION_THEME, ACTION_HIDE, ACTION_SHOW, ACTION_EXIT,
    ACTION_RELOAD, ACTION_SYSTEM_THEME, ACTION_REMOTE_STOP, ACTION_X11_CONSENT, ACTION_READY_MODE, ACTION_AUTO_UPDATE, ACTION_TERMINAL_PREF, ACTION_TERMINAL_STOP, ACTION_HELPER_WITHDRAW };
static GtkWidget *window, *logo, *status, *server_entry, *grant_entry, *grant_label;
static GtkWidget *pair_button, *connect_button, *disconnect_button, *unpair_button;
static GtkWidget *startup, *theme, *hide_button, *reload_button;
static GtkWidget *auto_update, *terminal_switch, *terminal_notice, *terminal_stop_button, *menu_terminal_stop;
static GtkWidget *menu_connect, *menu_disconnect;
static GtkWidget *elevated_status, *elevated_stop;
static GtkWidget *menu_remote_stop, *remote_stop_button, *remote_notice, *x11_consent;
static GtkWidget *ready_mode, *ready_row, *ready_status;
static gboolean remote_active, terminal_active;
static AppIndicator *indicator;
static GSettings *system_settings;
static GQueue actions = G_QUEUE_INIT;
static guint watcher_id, startup_timer;
static gboolean startup_pending, hide_intent, auto_hide_ready;
static gboolean watcher_present, indicator_connected, updating, initial_dark;
static GdkPixbuf *light_logo, *dark_logo;

static void queue_action(int action) {
    if (!updating) g_queue_push_tail(&actions, GINT_TO_POINTER(action));
}
static void clicked(GtkWidget *widget, gpointer action) {
    (void)widget;
    int value = GPOINTER_TO_INT(action);
    if (!updating && value != ACTION_HIDE) hide_intent = FALSE;
    queue_action(value);
}
static gboolean window_interaction(GtkWidget *widget, GdkEvent *event, gpointer data) {
    (void)widget; (void)event; (void)data;
    // A user interacting with the fallback window takes precedence over
    // a late watcher registration. Explicit minimize remains available.
    hide_intent = FALSE;
    return FALSE;
}
static void system_theme_changed(GSettings *settings, gchar *key, gpointer data) {
    (void)settings; (void)key; (void)data;
    queue_action(ACTION_SYSTEM_THEME);
}
static gboolean close_window(GtkWidget *widget, GdkEvent *event, gpointer data) {
    (void)widget; (void)event; (void)data;
    queue_action(ACTION_HIDE);
    return TRUE;
}
static gboolean tray_ready(void) {
    return watcher_present && indicator_connected;
}
static gboolean startup_fallback(gpointer data) {
    (void)data;
    startup_timer = 0;
    startup_pending = FALSE;
    if (!tray_ready()) {
        gtk_widget_show(window);
        gtk_window_present(GTK_WINDOW(window));
    }
    return G_SOURCE_REMOVE;
}
static void update_tray(void) {
    gboolean ready = tray_ready();
    gtk_widget_set_sensitive(hide_button, ready);
    if (ready && startup_pending) {
        startup_pending = FALSE;
        if (startup_timer) { g_source_remove(startup_timer); startup_timer = 0; }
    }
    if ((remote_active || terminal_active) && !ready) {
        gtk_widget_show(window);
        gtk_window_deiconify(GTK_WINDOW(window));
    }
    if (ready && hide_intent && auto_hide_ready) {
        gtk_widget_hide(window);
    } else if (!ready && !startup_pending && !gtk_widget_get_visible(window)) {
        gtk_widget_show(window);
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
static gboolean window_state(GtkWidget *widget, GdkEventWindowState *event, gpointer data) {
    (void)widget; (void)data;
    if (remote_active && !tray_ready() && (event->new_window_state & GDK_WINDOW_STATE_ICONIFIED))
        queue_action(ACTION_REMOTE_STOP);
    if (terminal_active && !tray_ready() && (event->new_window_state & GDK_WINDOW_STATE_ICONIFIED))
        queue_action(ACTION_TERMINAL_STOP);
    return FALSE;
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
static GtkWidget *add_label(GtkWidget *box, const char *value) {
    GtkWidget *label = gtk_label_new(value);
    gtk_label_set_xalign(GTK_LABEL(label), 0.0);
    gtk_box_pack_start(GTK_BOX(box), label, FALSE, FALSE, 0);
    return label;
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
static void ready_changed(GObject *widget, GParamSpec *spec, gpointer data) {
    (void)widget; (void)spec; (void)data;
    queue_action(ACTION_READY_MODE);
}
static void auto_update_changed(GObject *widget, GParamSpec *spec, gpointer data) {
    (void)widget; (void)spec; (void)data;
    queue_action(ACTION_AUTO_UPDATE);
}
static void terminal_changed(GObject *widget, GParamSpec *spec, gpointer data) {
    (void)widget; (void)spec; (void)data;
    queue_action(ACTION_TERMINAL_PREF);
}
static int desktop_init(const unsigned char *light, size_t light_size,
                        const unsigned char *dark, size_t dark_size, int auto_start, const char *version) {
    if (!gtk_init_check(NULL, NULL)) return 0;
    g_set_application_name("AllMy Remote");
    startup_pending = auto_start != 0;
    hide_intent = startup_pending;
    auto_hide_ready = FALSE;
    window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(window), "AllMy Remote");
    gtk_window_set_default_size(GTK_WINDOW(window), 480, 540);
    gtk_window_set_icon_name(GTK_WINDOW(window), "computer");
    g_signal_connect(window, "delete-event", G_CALLBACK(close_window), NULL);
    g_signal_connect(window, "window-state-event", G_CALLBACK(window_state), NULL);
    gtk_widget_add_events(window, GDK_BUTTON_PRESS_MASK | GDK_KEY_PRESS_MASK);
    g_signal_connect(window, "button-press-event", G_CALLBACK(window_interaction), NULL);
    g_signal_connect(window, "key-press-event", G_CALLBACK(window_interaction), NULL);
    GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_container_set_border_width(GTK_CONTAINER(box), 20);
    gtk_container_add(GTK_CONTAINER(window), box);
    light_logo = load_logo(light, light_size);
    dark_logo = load_logo(dark, dark_size);
    logo = gtk_image_new_from_pixbuf(light_logo);
    gtk_box_pack_start(GTK_BOX(box), logo, FALSE, FALSE, 8);
    if (!light_logo) add_label(box, "AllMy Remote");
    GtkWidget *subtitle = gtk_label_new("Linux Agent");
    gtk_box_pack_start(GTK_BOX(box), subtitle, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(box), gtk_separator_new(GTK_ORIENTATION_HORIZONTAL), FALSE, FALSE, 4);
    GtkWidget *device_label = add_label(box, "This Linux device");
    gtk_style_context_add_class(gtk_widget_get_style_context(device_label), "title");
    status = gtk_label_new("Loading protected enrollment…");
    gtk_label_set_xalign(GTK_LABEL(status), 0.0);
    gtk_label_set_line_wrap(GTK_LABEL(status), TRUE);
    gtk_box_pack_start(GTK_BOX(box), status, FALSE, FALSE, 4);
    remote_notice = add_label(box, "REMOTE VIEW ACTIVE");
    remote_stop_button = add_button(box, "Stop remote view", ACTION_REMOTE_STOP);
    gtk_widget_set_no_show_all(remote_notice, TRUE);
    gtk_widget_set_no_show_all(remote_stop_button, TRUE);
    terminal_notice = add_label(box, "REMOTE TERMINAL ACTIVE");
    terminal_stop_button = add_button(box, "Stop remote terminal", ACTION_TERMINAL_STOP);
    gtk_widget_set_no_show_all(terminal_notice, TRUE);
    gtk_widget_set_no_show_all(terminal_stop_button, TRUE);
    add_label(box, "HTTPS server");
    server_entry = gtk_entry_new();
    gtk_entry_set_max_length(GTK_ENTRY(server_entry), 512);
    gtk_entry_set_placeholder_text(GTK_ENTRY(server_entry), "https://remote.example.com");
    gtk_box_pack_start(GTK_BOX(box), server_entry, FALSE, FALSE, 0);
    grant_label = add_label(box, "One-time enrollment grant");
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
    gtk_box_set_child_packing(GTK_BOX(row), connect_button, TRUE, TRUE, 0, GTK_PACK_START);
    gtk_box_set_child_packing(GTK_BOX(row), disconnect_button, TRUE, TRUE, 0, GTK_PACK_START);
    gtk_box_pack_start(GTK_BOX(box), gtk_separator_new(GTK_ORIENTATION_HORIZONTAL), FALSE, FALSE, 5);
    add_label(box, "Preferences");
    startup = gtk_check_button_new_with_label("Start with Linux (current user)");
    gtk_box_pack_start(GTK_BOX(box), startup, FALSE, FALSE, 0);
    g_signal_connect(startup, "toggled", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_STARTUP));
    x11_consent = gtk_check_button_new_with_label("Allow native X11 remote viewing (this enrollment)");
    gtk_box_pack_start(GTK_BOX(box), x11_consent, FALSE, FALSE, 0);
    g_signal_connect(x11_consent, "toggled", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_X11_CONSENT));
    gtk_widget_set_no_show_all(x11_consent, TRUE);
    ready_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), ready_row, FALSE, FALSE, 0);
    GtkWidget *ready_label = gtk_label_new("Remote Ready Mode");
    gtk_label_set_xalign(GTK_LABEL(ready_label), 0.0);
    gtk_box_pack_start(GTK_BOX(ready_row), ready_label, TRUE, TRUE, 0);
    ready_mode = gtk_switch_new();
    gtk_widget_set_halign(ready_mode, GTK_ALIGN_END);
    gtk_style_context_add_class(gtk_widget_get_style_context(ready_mode), "allmy-ready-switch");
    GtkCssProvider *ready_css = gtk_css_provider_new();
    gtk_css_provider_load_from_data(ready_css,
        "switch.allmy-ready-switch { border-radius: 20px; } "
        "switch.allmy-ready-switch slider { border-radius: 20px; } "
        "switch.allmy-ready-switch:checked { background-color: #34c759; background-image: none; border-color: #34c759; }", -1, NULL);
    gtk_style_context_add_provider(gtk_widget_get_style_context(ready_mode),
        GTK_STYLE_PROVIDER(ready_css), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
    g_object_unref(ready_css);
    gtk_box_pack_end(GTK_BOX(ready_row), ready_mode, FALSE, FALSE, 0);
    g_signal_connect(ready_mode, "notify::active", G_CALLBACK(ready_changed), NULL);
    gtk_widget_show_all(ready_row);
    gtk_widget_set_no_show_all(ready_row, TRUE);
    ready_status = add_label(box, "Remote Ready Mode: Off");
    gtk_label_set_line_wrap(GTK_LABEL(ready_status), TRUE);
    gtk_widget_set_no_show_all(ready_status, TRUE);
    hide_button = add_button(box, "Minimize to tray", ACTION_HIDE);
    GtkWidget *update_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), update_row, FALSE, FALSE, 0);
    GtkWidget *update_label = gtk_label_new("Auto Update");
    gtk_label_set_xalign(GTK_LABEL(update_label), 0.0);
    gtk_box_pack_start(GTK_BOX(update_row), update_label, TRUE, TRUE, 0);
    auto_update = gtk_switch_new();
    gtk_widget_set_halign(auto_update, GTK_ALIGN_END);
    gtk_widget_set_tooltip_text(auto_update, "Install new versions automatically");
    gtk_box_pack_end(GTK_BOX(update_row), auto_update, FALSE, FALSE, 0);
    g_signal_connect(auto_update, "notify::active", G_CALLBACK(auto_update_changed), NULL);
    GtkWidget *terminal_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), terminal_row, FALSE, FALSE, 0);
    GtkWidget *terminal_label = gtk_label_new("Remote Terminal");
    gtk_label_set_xalign(GTK_LABEL(terminal_label), 0.0);
    gtk_box_pack_start(GTK_BOX(terminal_row), terminal_label, TRUE, TRUE, 0);
    terminal_switch = gtk_switch_new();
    gtk_widget_set_halign(terminal_switch, GTK_ALIGN_END);
    gtk_widget_set_tooltip_text(terminal_switch, "Allow remote shell as this user");
    gtk_box_pack_end(GTK_BOX(terminal_row), terminal_switch, FALSE, FALSE, 0);
    g_signal_connect(terminal_switch, "notify::active", G_CALLBACK(terminal_changed), NULL);
    gtk_widget_set_sensitive(terminal_switch, FALSE);
    GtkWidget *elevated_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), elevated_row, FALSE, FALSE, 0);
    elevated_status = gtk_label_new("Elevated Terminal: Unavailable");
    gtk_label_set_xalign(GTK_LABEL(elevated_status), 0.0);
    gtk_label_set_line_wrap(GTK_LABEL(elevated_status), TRUE);
    gtk_box_pack_start(GTK_BOX(elevated_row), elevated_status, TRUE, TRUE, 0);
    elevated_stop = gtk_button_new_with_label("Stop helper");
    gtk_box_pack_end(GTK_BOX(elevated_row), elevated_stop, FALSE, FALSE, 0);
    g_signal_connect(elevated_stop, "clicked", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_HELPER_WITHDRAW));
    gtk_widget_set_sensitive(elevated_stop, FALSE);
    add_label(box, "Appearance");
    theme = gtk_combo_box_text_new();
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "light", "Light");
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "auto", "Auto");
    gtk_combo_box_text_append(GTK_COMBO_BOX_TEXT(theme), "dark", "Dark");
    gtk_box_pack_start(GTK_BOX(box), theme, FALSE, FALSE, 0);
    g_signal_connect(theme, "changed", G_CALLBACK(clicked), GINT_TO_POINTER(ACTION_THEME));
    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_pack_start(GTK_BOX(box), footer, FALSE, FALSE, 0);
    unpair_button = add_button(footer, "Unpair device", ACTION_UNPAIR);
    GtkWidget *exit_button = add_button(footer, "Exit", ACTION_EXIT);
    gtk_box_set_child_packing(GTK_BOX(footer), unpair_button, TRUE, TRUE, 0, GTK_PACK_START);
    gtk_box_set_child_packing(GTK_BOX(footer), exit_button, TRUE, TRUE, 0, GTK_PACK_START);
    GtkWidget *version_label = gtk_label_new(version);
    gtk_style_context_add_class(gtk_widget_get_style_context(version_label), "dim-label");
    gtk_box_pack_start(GTK_BOX(box), version_label, FALSE, FALSE, 3);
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
    menu_remote_stop = add_menu(menu, "Stop remote view", ACTION_REMOTE_STOP);
    gtk_widget_set_sensitive(menu_remote_stop, FALSE);
    menu_terminal_stop = add_menu(menu, "Stop remote terminal", ACTION_TERMINAL_STOP);
    gtk_widget_set_sensitive(menu_terminal_stop, FALSE);
    add_menu(menu, "Exit", ACTION_EXIT);
    gtk_widget_show_all(menu);
    indicator = app_indicator_new("allmy-remote", "computer", APP_INDICATOR_CATEGORY_APPLICATION_STATUS);
    if (indicator) {
        g_signal_connect(indicator, "connection-changed", G_CALLBACK(indicator_connection), NULL);
        app_indicator_set_menu(indicator, GTK_MENU(menu));
        app_indicator_set_attention_icon_full(indicator, "dialog-error", "Remote view active");
        app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ACTIVE);
        watcher_id = g_bus_watch_name(G_BUS_TYPE_SESSION, "org.kde.StatusNotifierWatcher",
            G_BUS_NAME_WATCHER_FLAGS_NONE, watcher_appeared, watcher_vanished, NULL, NULL);
    }
    gtk_widget_show_all(box);
    if (startup_pending) startup_timer = g_timeout_add_seconds(12, startup_fallback, NULL);
    else gtk_widget_show(window);
    return 1;
}
static void desktop_set_status(const char *message) {
    gtk_label_set_text(GTK_LABEL(status), message);
}
static void desktop_set_keyring_action(const char *label) {
    gtk_button_set_label(GTK_BUTTON(reload_button), label);
}
static void desktop_set_state(int ready, int paired, int busy, int connected) {
    gtk_widget_set_visible(grant_label, ready && !paired);
    gtk_widget_set_visible(grant_entry, ready && !paired);
    gtk_widget_set_visible(pair_button, ready && !paired);
    gtk_widget_set_visible(reload_button, !ready && !busy);
    gtk_widget_set_visible(connect_button, ready && paired && !connected);
    gtk_widget_set_visible(disconnect_button, connected);
    gtk_widget_set_sensitive(server_entry, ready && !paired && !busy);
    gtk_widget_set_sensitive(grant_entry, ready && !paired && !busy);
    gtk_widget_set_sensitive(pair_button, ready && !paired && !busy);
    gtk_widget_set_sensitive(reload_button, !ready && !busy);
    gtk_widget_set_sensitive(connect_button, ready && paired && !busy);
    gtk_widget_set_sensitive(disconnect_button, connected);
    gtk_widget_set_sensitive(unpair_button, ready && paired && !busy);
    gtk_widget_set_sensitive(startup, ready && paired && !busy);
    gtk_widget_set_visible(x11_consent, ready && paired && g_strcmp0(g_getenv("XDG_SESSION_TYPE"), "x11") == 0);
    gtk_widget_set_sensitive(x11_consent, ready && paired && !busy);
    gboolean ready_visible = ready && paired && g_strcmp0(g_getenv("XDG_SESSION_TYPE"), "wayland") == 0;
    gtk_widget_set_visible(ready_row, ready_visible);
    gtk_widget_set_visible(ready_status, ready_visible);
    gtk_widget_set_sensitive(ready_mode, ready_visible && (!busy || connected));
    gtk_widget_set_sensitive(menu_connect, ready && paired && !busy);
    gtk_widget_set_sensitive(menu_disconnect, connected);
    auto_hide_ready = ready && paired && connected;
    update_tray();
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
static void desktop_set_auto_update(int enabled) {
    updating = TRUE;
    gtk_switch_set_active(GTK_SWITCH(auto_update), enabled);
    updating = FALSE;
}
static int desktop_auto_update(void) { return gtk_switch_get_active(GTK_SWITCH(auto_update)); }
static void desktop_set_terminal(int enabled) {
    updating = TRUE;
    gtk_switch_set_active(GTK_SWITCH(terminal_switch), enabled);
    updating = FALSE;
}
static int desktop_terminal(void) { return gtk_switch_get_active(GTK_SWITCH(terminal_switch)); }
static void desktop_terminal_sensitive(int enabled) {
    gtk_widget_set_sensitive(terminal_switch, enabled);
}
static void desktop_set_elevated(const char *label, int can_stop) {
    if (g_strcmp0(gtk_label_get_text(GTK_LABEL(elevated_status)), label) != 0)
        gtk_label_set_text(GTK_LABEL(elevated_status), label);
    gtk_widget_set_sensitive(elevated_stop, can_stop);
}
static int desktop_confirm_terminal(void) {
    GtkWidget *dialog = gtk_message_dialog_new(GTK_WINDOW(window), GTK_DIALOG_MODAL,
        GTK_MESSAGE_WARNING, GTK_BUTTONS_OK_CANCEL,
        "Allow the authenticated dashboard operator to open a Bash terminal as this user without a separate local prompt each time?");
    gtk_dialog_set_default_response(GTK_DIALOG(dialog), GTK_RESPONSE_CANCEL);
    int response = gtk_dialog_run(GTK_DIALOG(dialog));
    gtk_widget_destroy(dialog);
    return response == GTK_RESPONSE_OK;
}
static void desktop_set_x11_consent(int enabled) {
    updating = TRUE;
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(x11_consent), enabled);
    updating = FALSE;
}
static int desktop_x11_consent(void) { return gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(x11_consent)); }
static int desktop_confirm_x11(void) {
    GtkWidget *dialog = gtk_message_dialog_new(GTK_WINDOW(window), GTK_DIALOG_MODAL,
        GTK_MESSAGE_WARNING, GTK_BUTTONS_OK_CANCEL,
        "Allow this enrollment to view the native X11 primary display without a per-session portal prompt? Only an active unlocked local session is eligible. Revoke by disconnecting and disabling this preference.");
    int response = gtk_dialog_run(GTK_DIALOG(dialog));
    gtk_widget_destroy(dialog);
    return response == GTK_RESPONSE_OK;
}
static void desktop_set_ready_mode(int enabled) {
    updating = TRUE;
    gtk_switch_set_active(GTK_SWITCH(ready_mode), enabled);
    updating = FALSE;
}
static int desktop_ready_mode(void) { return gtk_switch_get_active(GTK_SWITCH(ready_mode)); }
static void desktop_set_ready_status(const char *message) {
    gtk_label_set_text(GTK_LABEL(ready_status), message);
}
static int desktop_confirm_ready_mode(void) {
    GtkWidget *dialog = gtk_message_dialog_new(GTK_WINDOW(window), GTK_DIALOG_MODAL,
        GTK_MESSAGE_WARNING, GTK_BUTTONS_OK_CANCEL,
        "Remote Ready Mode prevents automatic idle locking while the connected agent runs. "
        "The monitor may sleep independently and wake during a remote view. Anyone with physical access "
        "can use the unlocked desktop. Manual lock remains protected. Enable only in a trusted location?");
    gtk_dialog_set_default_response(GTK_DIALOG(dialog), GTK_RESPONSE_CANCEL);
    int response = gtk_dialog_run(GTK_DIALOG(dialog));
    gtk_widget_destroy(dialog);
    return response == GTK_RESPONSE_OK;
}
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
static int desktop_visible(void) { return gtk_widget_get_visible(window); }
static int desktop_hide(void) {
    if (!tray_ready()) return 0;
    hide_intent = TRUE;
    gtk_widget_hide(window);
    return 1;
}
static void desktop_show(void) {
    hide_intent = FALSE;
    startup_pending = FALSE;
    if (startup_timer) { g_source_remove(startup_timer); startup_timer = 0; }
    gtk_widget_show(window);
    gtk_window_present(GTK_WINDOW(window));
}
static int desktop_next_action(void) {
    return GPOINTER_TO_INT(g_queue_pop_head(&actions));
}
static void desktop_wait(void) { g_main_context_iteration(NULL, TRUE); }
static void desktop_wake(void) { g_main_context_wakeup(g_main_context_default()); }
// The compositor's native ScreenCast indicator remains authoritative.
// Use the existing tray and main status instead of a second popup.
static int desktop_remote_open(void) {
    if (remote_active || terminal_active) return 0;
    remote_active = TRUE;
    gtk_widget_show(remote_notice);
    gtk_widget_show(remote_stop_button);
    if (!tray_ready()) {
        gtk_widget_show(window);
        gtk_window_deiconify(GTK_WINDOW(window));
        gtk_window_present(GTK_WINDOW(window));
    }
    gtk_widget_set_sensitive(menu_remote_stop, TRUE);
    if (indicator) app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ATTENTION);
    desktop_set_status("Connected; remote view active.");
    return 1;
}
static void desktop_remote_close(void) {
    if (!remote_active) return;
    remote_active = FALSE;
    gtk_widget_hide(remote_notice);
    gtk_widget_hide(remote_stop_button);
    gtk_widget_set_sensitive(menu_remote_stop, FALSE);
    if (indicator) app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ACTIVE);
    desktop_set_status("Connected; presence active.");
}
static int desktop_terminal_open_mode(int elevated) {
    if (remote_active || terminal_active) return 0;
    terminal_active = TRUE;
    gtk_label_set_text(GTK_LABEL(terminal_notice), elevated ? "ELEVATED TERMINAL ACTIVE" : "REMOTE TERMINAL ACTIVE");
    gtk_widget_show(terminal_notice);
    gtk_widget_show(terminal_stop_button);
    if (!tray_ready()) {
        gtk_widget_show(window);
        gtk_window_deiconify(GTK_WINDOW(window));
        gtk_window_present(GTK_WINDOW(window));
    }
    gtk_widget_set_sensitive(menu_terminal_stop, TRUE);
    if (indicator) {
        app_indicator_set_attention_icon_full(indicator, "dialog-error", elevated ? "Elevated terminal active" : "Remote terminal active");
        app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ATTENTION);
    }
    desktop_set_status(elevated ? "Connected; elevated terminal active." : "Connected; terminal active.");
    return 1;
}
static int desktop_terminal_open(void) { return desktop_terminal_open_mode(0); }
static void desktop_terminal_close(void) {
    if (!terminal_active) return;
    terminal_active = FALSE;
    gtk_widget_hide(terminal_notice);
    gtk_widget_hide(terminal_stop_button);
    gtk_widget_set_sensitive(menu_terminal_stop, FALSE);
    if (indicator) {
        app_indicator_set_attention_icon_full(indicator, "dialog-error", "Remote view active");
        app_indicator_set_status(indicator, APP_INDICATOR_STATUS_ACTIVE);
    }
    desktop_set_status("Connected; presence active.");
}
static void desktop_destroy(void) {
    desktop_terminal_close();
    desktop_remote_close();
    if (startup_timer) { g_source_remove(startup_timer); startup_timer = 0; }
    startup_pending = FALSE;
    hide_intent = auto_hide_ready = FALSE;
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
