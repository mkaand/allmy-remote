//go:build linux && cgo && linuxdesktop

package main

/*
#cgo pkg-config: libsecret-1
#include <libsecret/secret.h>
#include <stdlib.h>
#include <string.h>

static const SecretSchema enrollment_schema = {
    "com.allmy.Remote.Enrollment", SECRET_SCHEMA_NONE,
    { {"application", SECRET_SCHEMA_ATTRIBUTE_STRING}, {NULL, 0} }
};

static const SecretSchema restore_schema = {
    "com.allmy.Remote.ScreenCast", SECRET_SCHEMA_NONE,
    { {"binding", SECRET_SCHEMA_ATTRIBUTE_STRING}, {NULL, 0} }
};

enum { KEY_READY, KEY_UNAVAILABLE, KEY_MISSING, KEY_LOCKED, KEY_CANCELLED, KEY_INVALID };

static int error_status(GError *err) {
    int status = err && g_error_matches(err, G_IO_ERROR, G_IO_ERROR_CANCELLED)
        ? KEY_CANCELLED : KEY_UNAVAILABLE;
    if (err) g_error_free(err);
    return status;
}

static SecretService *open_service(GCancellable *cancel, int *status) {
    GError *err = NULL;
    SecretService *service = secret_service_open_sync(SECRET_TYPE_SERVICE, NULL,
        SECRET_SERVICE_NONE, cancel, &err);
    if (!service || err) {
        *status = error_status(err);
        if (service) g_object_unref(service);
        return NULL;
    }
    return service;
}

static SecretCollection *default_collection(SecretService *service, GCancellable *cancel, int *status) {
    GError *err = NULL;
    SecretCollection *collection = secret_collection_for_alias_sync(service,
        SECRET_COLLECTION_DEFAULT, SECRET_COLLECTION_NONE, cancel, &err);
    if (err) {
        *status = error_status(err);
        if (collection) g_object_unref(collection);
        return NULL;
    }
    *status = !collection ? KEY_MISSING :
        secret_collection_get_locked(collection) ? KEY_LOCKED : KEY_READY;
    return collection;
}

static GList *find_enrollment(SecretService *service, SecretSearchFlags flags,
                              GCancellable *cancel, GError **err) {
    GHashTable *attributes = g_hash_table_new(g_str_hash, g_str_equal);
    g_hash_table_insert(attributes, "application", "allmy-remote");
    GList *items = secret_service_search_sync(service, &enrollment_schema,
        attributes, flags, cancel, err);
    g_hash_table_unref(attributes);
    return items;
}

// Explicit user action only; never invoked by a background check.
static int prepare_collection(int action, GCancellable *cancel) {
    int status = KEY_UNAVAILABLE;
    SecretService *service = open_service(cancel, &status);
    if (!service) return status;
    SecretCollection *collection = default_collection(service, cancel, &status);
    GError *err = NULL;
    if (action == KEY_LOCKED && status == KEY_LOCKED) {
        GList *objects = g_list_append(NULL, collection);
        gint count = secret_service_unlock_sync(service, objects, cancel, NULL, &err);
        g_list_free(objects);
        status = err ? error_status(err) : count > 0 ? KEY_READY : KEY_CANCELLED;
    } else if (action == KEY_MISSING && status == KEY_MISSING) {
        // An existing enrollment must be recovered, never silently replaced.
        GList *items = find_enrollment(service, SECRET_SEARCH_ALL, cancel, &err);
        if (err) {
            status = error_status(err);
        } else if (items) {
            status = KEY_INVALID;
        } else {
            collection = secret_collection_create_sync(service, "Default keyring",
                SECRET_COLLECTION_DEFAULT, SECRET_COLLECTION_CREATE_NONE, cancel, &err);
            status = err ? error_status(err) : collection ? KEY_READY : KEY_CANCELLED;
        }
        g_list_free_full(items, g_object_unref);
    }
    if (collection) g_object_unref(collection);
    g_object_unref(service);
    return status;
}

// No SECRET_SEARCH_UNLOCK: a passive check must not trigger authentication.
static char *enrollment_lookup(int *status, GCancellable *cancel) {
    SecretService *service = open_service(cancel, status);
    if (!service) return NULL;
    SecretCollection *collection = default_collection(service, cancel, status);
    if (collection) g_object_unref(collection);
    char *value = NULL;
    if (*status == KEY_READY) {
        GError *err = NULL;
        GList *items = find_enrollment(service,
            SECRET_SEARCH_ALL | SECRET_SEARCH_LOAD_SECRETS, cancel, &err);
        if (err) {
            *status = error_status(err);
        } else if (items) {
            SecretItem *item = SECRET_ITEM(items->data);
            if (items->next || secret_item_get_locked(item)) {
                *status = KEY_INVALID;
            } else {
                SecretValue *secret = secret_item_get_secret(item);
                const char *text = secret ? secret_value_get_text(secret) : NULL;
                if (text && strlen(text) > 0 && strlen(text) <= 16384)
                    value = g_strdup(text);
                else
                    *status = KEY_INVALID;
                if (secret) secret_value_unref(secret);
            }
        }
        g_list_free_full(items, g_object_unref);
    }
    g_object_unref(service);
    return value;
}

static int default_collection_unlocked(GCancellable *cancel) {
    int status = KEY_UNAVAILABLE;
    SecretService *service = open_service(cancel, &status);
    if (!service) return 0;
    SecretCollection *collection = default_collection(service, cancel, &status);
    if (collection) g_object_unref(collection);
    g_object_unref(service);
    return status == KEY_READY;
}

static int enrollment_store(const char *value, GCancellable *cancel) {
    if (!default_collection_unlocked(cancel)) return 0;
    GError *err = NULL;
    gboolean ok = secret_password_store_sync(&enrollment_schema,
        SECRET_COLLECTION_DEFAULT, "AllMy Remote enrollment", value,
        cancel, &err, "application", "allmy-remote", NULL);
    if (err) { g_error_free(err); return 0; }
    return ok;
}

static int enrollment_clear(GCancellable *cancel) {
    if (!default_collection_unlocked(cancel)) return 0;
    GError *err = NULL;
    secret_password_clear_sync(&enrollment_schema, cancel, &err,
        "application", "allmy-remote", NULL);
    if (err) { g_error_free(err); return 0; }
    return 1;
}

// Load and delete the one-use token under the existing exclusive agent lock.
static char *restore_take(const char *binding, int *status, GCancellable *cancel) {
    SecretService *service = open_service(cancel, status);
    if (!service) return NULL;
    SecretCollection *collection = default_collection(service, cancel, status);
    if (collection) g_object_unref(collection);
    char *value = NULL;
    if (*status == KEY_READY) {
        GHashTable *attrs = g_hash_table_new(g_str_hash, g_str_equal);
        g_hash_table_insert(attrs, "binding", (gpointer)binding);
        GError *err = NULL;
        GList *items = secret_service_search_sync(service, &restore_schema, attrs,
            SECRET_SEARCH_ALL | SECRET_SEARCH_LOAD_SECRETS, cancel, &err);
        g_hash_table_unref(attrs);
        if (err) *status = error_status(err);
        else if (items) {
            SecretItem *item = SECRET_ITEM(items->data);
            if (items->next || secret_item_get_locked(item)) *status = KEY_INVALID;
            else {
                SecretValue *secret = secret_item_get_secret(item);
                const char *text = secret ? secret_value_get_text(secret) : NULL;
                if (text && *text && strlen(text) <= 4096 && g_utf8_validate(text, -1, NULL)) {
                    if (secret_item_delete_sync(item, cancel, &err)) value = g_strdup(text);
                    else *status = error_status(err);
                } else *status = KEY_INVALID;
                if (secret) secret_value_unref(secret);
            }
        }
        g_list_free_full(items, g_object_unref);
    }
    g_object_unref(service);
    return value;
}
static int restore_store(const char *binding, const char *value, GCancellable *cancel) {
    if (!default_collection_unlocked(cancel)) return 0;
    GError *err = NULL;
    gboolean ok = secret_password_store_sync(&restore_schema, SECRET_COLLECTION_DEFAULT,
        "AllMy Remote screen sharing permission", value, cancel, &err, "binding", binding, NULL);
    if (err) { g_error_free(err); return 0; }
    return ok;
}
static void release_lookup(char *value) {
    volatile char *p = value;
    size_t size = strlen(value);
    while (size--) *p++ = 0;
    g_free(value);
}

static void wipe_free(char *value, size_t size) {
    volatile char *p = value;
    while (size--) *p++ = 0;
    free(value);
}
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/agent"
)

type keyringStatus int

const keyringReady keyringStatus = C.KEY_READY
const keyringUnavailable keyringStatus = C.KEY_UNAVAILABLE
const keyringMissing keyringStatus = C.KEY_MISSING
const keyringLocked keyringStatus = C.KEY_LOCKED
const keyringCancelled keyringStatus = C.KEY_CANCELLED
const keyringInvalid keyringStatus = C.KEY_INVALID

func (status keyringStatus) Error() string {
	switch status {
	case keyringMissing:
		return "Default keyring missing. Set up secure storage."
	case keyringLocked:
		return "Default keyring locked. Unlock to continue."
	case keyringCancelled:
		return "Keyring operation cancelled or timed out. Retry when ready."
	case keyringInvalid:
		return "Protected enrollment inaccessible or ambiguous. Review it in the system keyring."
	default:
		return "Secret Service unavailable. Check the desktop keyring and retry."
	}
}

// Cancel native calls on exit or deadline, without racing unref.
func keyringCancellation(ctx context.Context, limit time.Duration) (*C.GCancellable, func()) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	native := C.g_cancellable_new()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		C.g_cancellable_cancel(native)
		close(done)
	})
	return native, func() {
		if !stop() {
			<-done
		}
		cancel()
		C.g_object_unref(C.gpointer(unsafe.Pointer(native)))
	}
}

func prepareLinuxKeyring(ctx context.Context, action keyringStatus) error {
	native, done := keyringCancellation(ctx, 2*time.Minute)
	defer done()
	status := keyringStatus(C.prepare_collection(C.int(action), native))
	if status != keyringReady {
		return status
	}
	return nil
}

func loadKeyringEnrollmentContext(ctx context.Context) (agent.State, bool, error) {
	var state agent.State
	native, done := keyringCancellation(ctx, 10*time.Second)
	defer done()
	var status C.int
	raw := C.enrollment_lookup(&status, native)
	if raw != nil {
		defer C.release_lookup(raw)
	}
	if keyringStatus(status) != keyringReady {
		return state, false, keyringStatus(status)
	}
	if raw == nil {
		return state, false, nil
	}
	n := C.strlen(raw)
	if n == 0 || n > 16384 {
		return state, false, keyringInvalid
	}
	data := C.GoBytes(unsafe.Pointer(raw), C.int(n))
	defer clear(data)
	if json.Unmarshal(data, &state) != nil || !state.Valid() {
		return agent.State{}, false, keyringInvalid
	}
	return state, true, nil
}

func saveKeyringEnrollment(state agent.State) error {
	native, done := keyringCancellation(context.Background(), 30*time.Second)
	defer done()
	if !state.Valid() {
		return errors.New("invalid enrollment")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return errors.New("cannot encode enrollment")
	}
	defer clear(data)
	raw := C.CString(string(data))
	defer C.wipe_free(raw, C.size_t(len(data)+1))
	if C.enrollment_store(raw, native) == 0 {
		return errors.New("cannot save protected enrollment")
	}
	return nil
}

func clearKeyringEnrollment() error {
	native, done := keyringCancellation(context.Background(), 30*time.Second)
	defer done()
	if C.enrollment_clear(native) == 0 {
		return errors.New("cannot remove protected enrollment")
	}
	return nil
}

func restoreBinding(state agent.State) string {
	sum := sha256.Sum256([]byte("allmy-screen-cast-v1:" + state.Origin + ":" + state.ID + ":" + state.Credential))
	return hex.EncodeToString(sum[:])
}

func takeKeyringRestore(ctx context.Context, state agent.State) (string, error) {
	if !state.Valid() {
		return "", keyringInvalid
	}
	native, done := keyringCancellation(ctx, 3*time.Second)
	defer done()
	binding := C.CString(restoreBinding(state))
	defer C.free(unsafe.Pointer(binding))
	var status C.int
	raw := C.restore_take(binding, &status, native)
	if raw != nil {
		defer C.release_lookup(raw)
	}
	if keyringStatus(status) != keyringReady {
		return "", keyringStatus(status)
	}
	if raw == nil {
		return "", nil
	}
	return C.GoString(raw), nil
}

func saveKeyringRestore(ctx context.Context, state agent.State, token string) error {
	if !state.Valid() || len(token) == 0 || len(token) > 4096 {
		return keyringInvalid
	}
	native, done := keyringCancellation(ctx, 3*time.Second)
	defer done()
	binding := C.CString(restoreBinding(state))
	defer C.free(unsafe.Pointer(binding))
	raw := C.CString(token)
	defer C.wipe_free(raw, C.size_t(len(token)+1))
	if C.restore_store(binding, raw, native) == 0 {
		return errors.New("cannot save protected screen sharing permission")
	}
	return nil
}
