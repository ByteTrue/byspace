//go:build desktop && cgo && linux && amd64

#include "guest_webkit.h"
#include <gtk/gtk.h>
#include <webkit/webkit.h>
#include <X11/Xlib.h>
#include <X11/extensions/scrnsaver.h>
#include <string.h>

int bs_idle(void) {
    Display *d = XOpenDisplay(NULL);
    if (!d) return -1;
    XScreenSaverInfo info;
    int ok = XScreenSaverQueryInfo(d, DefaultRootWindow(d), &info);
    XCloseDisplay(d);
    return ok ? MIN(info.idle, INT_MAX) : -1;
}

static gboolean policy(WebKitWebView *v, WebKitPolicyDecision *decision,
                       WebKitPolicyDecisionType kind, gpointer data) {
    const char *uri = NULL;
    if (kind == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION) {
        WebKitNavigationAction *a = webkit_navigation_policy_decision_get_navigation_action(
            WEBKIT_NAVIGATION_POLICY_DECISION(decision));
        uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(a));
    } else if (kind == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
        WebKitResponsePolicyDecision *r = WEBKIT_RESPONSE_POLICY_DECISION(decision);
        if (webkit_response_policy_decision_is_mime_type_supported(r))
            uri = webkit_uri_response_get_uri(webkit_response_policy_decision_get_response(r));
    }
    if (uri && bsAllowed((uintptr_t)data, (char *)uri)) return FALSE;
    webkit_policy_decision_ignore(decision);
    return TRUE;
}

static gboolean deny(WebKitWebView *v, WebKitPermissionRequest *r, gpointer data) {
    webkit_permission_request_deny(r);
    return TRUE;
}
static gboolean no_auth(WebKitWebView *v, WebKitAuthenticationRequest *r, gpointer data) {
    webkit_authentication_request_cancel(r);
    return TRUE;
}
static void cancel_download(WebKitNetworkSession *session, WebKitDownload *download, gpointer data) {
    webkit_download_cancel(download);
}

static void changed(WebKitWebView *v, WebKitLoadEvent state, gpointer data) {
    char *uri = (char *)webkit_web_view_get_uri(v);
    int back = webkit_web_view_can_go_back(v), forward = webkit_web_view_can_go_forward(v);
    switch (state) {
    case WEBKIT_LOAD_STARTED:
        g_object_set_data(G_OBJECT(v), "bs-load-failed", NULL);
        bsEvent((uintptr_t)data, "did-start-loading", NULL, 0, 0);
        break;
    case WEBKIT_LOAD_COMMITTED:
        bsEvent((uintptr_t)data, "did-navigate", uri, back, forward);
        break;
    case WEBKIT_LOAD_FINISHED:
        if (g_object_get_data(G_OBJECT(v), "bs-load-failed")) break;
        bsEvent((uintptr_t)data, "dom-ready", NULL, 0, 0);
        bsEvent((uintptr_t)data, "did-stop-loading", uri, back, forward);
        break;
    default: break;
    }
}
static gboolean failed(WebKitWebView *v, WebKitLoadEvent state, const char *uri, GError *error, gpointer data) {
    // WebKit always emits FINISHED after load-failed, even on cancellation.
    g_object_set_data(G_OBJECT(v), "bs-load-failed", GINT_TO_POINTER(1));
    gboolean cancelled = g_error_matches(error, WEBKIT_NETWORK_ERROR, WEBKIT_NETWORK_ERROR_CANCELLED);
    bsEvent((uintptr_t)data, cancelled ? "load-cancelled" : "did-fail-load", NULL, 0, 0);
    return TRUE;
}
static void title(WebKitWebView *v, GParamSpec *spec, gpointer data) {
    bsEvent((uintptr_t)data, "page-title-updated", (char *)webkit_web_view_get_title(v), 0, 0);
}
static gboolean shortcut(GtkEventControllerKey *key, guint sym, guint code, GdkModifierType mod, gpointer data) {
    if (!(mod & GDK_CONTROL_MASK)) return FALSE;
    GtkWidget *widget = gtk_event_controller_get_widget(GTK_EVENT_CONTROLLER(key));
    if (sym == GDK_KEY_r) webkit_web_view_reload(WEBKIT_WEB_VIEW(widget));
    else if (sym == GDK_KEY_l || sym == GDK_KEY_t) {
        gtk_widget_grab_focus(gtk_overlay_get_child(GTK_OVERLAY(gtk_widget_get_parent(widget))));
        bsEvent((uintptr_t)data, "guest-shortcut", sym == GDK_KEY_l ? "focus-url" : "new-tab", 0, 0);
    } else return FALSE;
    return TRUE;
}

// Wails GTK4 puts the Expo view in a vertical box after its menu. Keep
// the native guest relative to the web content, not the top of the window.
static GtkOverlay *overlay(GtkWindow *window) {
    GtkWidget *box = gtk_window_get_child(window);
    if (!GTK_IS_BOX(box)) return NULL;
    GtkWidget *app = gtk_widget_get_last_child(box);
    if (GTK_IS_OVERLAY(app)) return GTK_OVERLAY(app);
    if (!WEBKIT_IS_WEB_VIEW(app)) return NULL;
    GtkWidget *layer = gtk_overlay_new();
    g_object_ref(app);
    gtk_box_remove(GTK_BOX(box), app);
    gtk_overlay_set_child(GTK_OVERLAY(layer), app);
    g_object_unref(app);
    gtk_box_append(GTK_BOX(box), layer);
    return GTK_OVERLAY(layer);
}

// WebKitGTK otherwise keeps even persistent cookies in memory. Share
// a single session per profile/workspace while its views are alive. The
// native views own the references; the lookup table is weak.
static GHashTable *sessions;
static void forget_session(gpointer key, GObject *session) {
    g_hash_table_remove(sessions, key);
}

static WebKitNetworkSession *partition(const char *directory) {
    if (!sessions) sessions = g_hash_table_new_full(g_str_hash, g_str_equal, g_free, NULL);
    WebKitNetworkSession *session = g_hash_table_lookup(sessions, directory);
    if (session) return g_object_ref(session);
    char *cache = g_build_filename(directory, "cache", NULL);
    session = webkit_network_session_new(directory, cache);
    g_free(cache);
    char *cookies = g_build_filename(directory, "cookies.sqlite", NULL);
    webkit_cookie_manager_set_persistent_storage(webkit_network_session_get_cookie_manager(session),
        cookies, WEBKIT_COOKIE_PERSISTENT_STORAGE_SQLITE);
    g_free(cookies);
    g_signal_connect(session, "download-started", G_CALLBACK(cancel_download), NULL);
    char *key = g_strdup(directory);
    g_hash_table_insert(sessions, key, session);
    g_object_weak_ref(G_OBJECT(session), forget_session, key);
    return session;
}

void *bs_open(void *parent, const char *directory, uintptr_t tab) {
    GtkOverlay *layer = overlay(GTK_WINDOW(parent));
    if (!layer) return NULL;
    // No default WebKit context, scheme handler, content manager or Wails
    // script handler is shared with the application renderer.
    WebKitWebContext *context = webkit_web_context_new();
    WebKitNetworkSession *session = partition(directory);
    GtkWidget *view = g_object_new(WEBKIT_TYPE_WEB_VIEW,
        "web-context", context, "network-session", session,
        "default-content-security-policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; frame-src 'none'; object-src 'none'; form-action 'self'; base-uri 'none'",
        NULL);
    g_object_unref(context);
    g_object_unref(session);
    gpointer data = (gpointer)tab;
    g_object_set_data(G_OBJECT(view), "bs-tab", data);
    g_signal_connect(view, "decide-policy", G_CALLBACK(policy), data);
    g_signal_connect(view, "permission-request", G_CALLBACK(deny), data);
    g_signal_connect(view, "authenticate", G_CALLBACK(no_auth), data);
    g_signal_connect(view, "load-changed", G_CALLBACK(changed), data);
    g_signal_connect(view, "load-failed", G_CALLBACK(failed), data);
    g_signal_connect(view, "notify::title", G_CALLBACK(title), data);
    GtkEventController *keys = gtk_event_controller_key_new();
    gtk_event_controller_set_propagation_phase(keys, GTK_PHASE_CAPTURE);
    g_signal_connect(keys, "key-pressed", G_CALLBACK(shortcut), data);
    gtk_widget_add_controller(view, keys);
    g_object_set_data(G_OBJECT(view), "bs-keys", keys);
    gtk_widget_set_visible(view, FALSE);
    gtk_widget_set_halign(view, GTK_ALIGN_START);
    gtk_widget_set_valign(view, GTK_ALIGN_START);
    gtk_overlay_add_overlay(layer, view);
    gtk_overlay_set_clip_overlay(layer, view, TRUE);
    return g_object_ref(view);
}

void bs_close(void *page) {
    GtkWidget *view = GTK_WIDGET(page);
    g_signal_handlers_disconnect_by_data(view, g_object_get_data(G_OBJECT(view), "bs-tab"));
    GtkEventController *keys = g_object_get_data(G_OBJECT(view), "bs-keys");
    gtk_widget_remove_controller(view, keys);
    GtkWidget *layer = gtk_widget_get_parent(view);
    if (GTK_IS_OVERLAY(layer)) gtk_overlay_remove_overlay(GTK_OVERLAY(layer), view);
    webkit_web_view_stop_loading(WEBKIT_WEB_VIEW(page));
    g_object_unref(view);
}

void bs_bounds(void *page, int x, int y, int w, int h) {
    GtkWidget *v = GTK_WIDGET(page);
    if (w > 0 && h > 0) {
        gtk_widget_set_margin_start(v, x);
        gtk_widget_set_margin_top(v, y);
        gtk_widget_set_size_request(v, w, h);
    }
    gtk_widget_set_visible(v, w > 0 && h > 0);
}
void bs_navigate(void *page, const char *url) {
    webkit_web_view_load_uri(page, url);
}
const char *bs_current(void *page) {
    if (!gtk_widget_get_mapped(page) || webkit_web_view_is_loading(page)) return NULL;
    return webkit_web_view_get_uri(page);
}
int bs_action(void *page, const char *action) {
    if (!strcmp(action, "focus")) return gtk_widget_grab_focus(page);
    if (!strcmp(action, "back")) webkit_web_view_go_back(page);
    else if (!strcmp(action, "forward")) webkit_web_view_go_forward(page);
    else if (!strcmp(action, "reload")) webkit_web_view_reload(page);
    else if (!strcmp(action, "stop")) webkit_web_view_stop_loading(page);
    else if (!strcmp(action, "devtools")) {
        webkit_settings_set_enable_developer_extras(webkit_web_view_get_settings(page), TRUE);
        webkit_web_inspector_show(webkit_web_view_get_inspector(page));
    } else return 0;
    return 1;
}
static void evaluated(GObject *v, GAsyncResult *r, gpointer data) {
    JSCValue *value = webkit_web_view_evaluate_javascript_finish(WEBKIT_WEB_VIEW(v), r, NULL);
    char *text = value && jsc_value_is_string(value) ? jsc_value_to_string(value) : NULL;
    bsResult((uintptr_t)data, text);
    g_free(text);
    g_clear_object(&value);
}
void bs_evaluate(void *page, const char *script, uintptr_t request) {
    webkit_web_view_evaluate_javascript(page, script, -1, "BySpaceTest", NULL, NULL, evaluated, (gpointer)request);
}
static void captured(GObject *v, GAsyncResult *r, gpointer data) {
    GdkTexture *texture = webkit_web_view_get_snapshot_finish(WEBKIT_WEB_VIEW(v), r, NULL);
    GBytes *png = texture ? gdk_texture_save_to_png_bytes(texture) : NULL;
    char *text = png ? g_base64_encode(g_bytes_get_data(png, NULL), g_bytes_get_size(png)) : NULL;
    bsResult((uintptr_t)data, text);
    g_free(text);
    g_clear_pointer(&png, g_bytes_unref);
    g_clear_object(&texture);
}
void bs_capture(void *page, uintptr_t request) {
    webkit_web_view_get_snapshot(page, WEBKIT_SNAPSHOT_REGION_VISIBLE, WEBKIT_SNAPSHOT_OPTIONS_NONE,
                                 NULL, captured, (gpointer)request);
}
