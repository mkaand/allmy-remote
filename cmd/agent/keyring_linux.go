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

static int default_collection_unlocked(void) {
    GError *err = NULL;
    SecretService *service = secret_service_get_sync(SECRET_SERVICE_NONE, NULL, &err);
    if (!service || err) {
        if (err) g_error_free(err);
        if (service) g_object_unref(service);
        return 0;
    }
    SecretCollection *collection = secret_collection_for_alias_sync(service,
        SECRET_COLLECTION_DEFAULT, SECRET_COLLECTION_NONE, NULL, &err);
    int unlocked = collection && !err && !secret_collection_get_locked(collection);
    if (err) g_error_free(err);
    if (collection) g_object_unref(collection);
    g_object_unref(service);
    return unlocked;
}

static char *enrollment_lookup(int *failed) {
    if (!default_collection_unlocked()) { *failed = 1; return NULL; }
    GError *err = NULL;
    char *value = secret_password_lookup_sync(&enrollment_schema, NULL, &err,
        "application", "allmy-remote", NULL);
    *failed = err != NULL;
    if (err) g_error_free(err);
    return value;
}

static int enrollment_store(const char *value) {
    if (!default_collection_unlocked()) return 0;
    GError *err = NULL;
    gboolean ok = secret_password_store_sync(&enrollment_schema,
        SECRET_COLLECTION_DEFAULT, "AllMy Remote enrollment", value,
        NULL, &err, "application", "allmy-remote", NULL);
    if (err) { g_error_free(err); return 0; }
    return ok;
}

static int enrollment_clear(void) {
    if (!default_collection_unlocked()) return 0;
    GError *err = NULL;
    secret_password_clear_sync(&enrollment_schema, NULL, &err,
        "application", "allmy-remote", NULL);
    if (err) { g_error_free(err); return 0; }
    return 1;
}

static void wipe_free(char *value, size_t size) {
    volatile char *p = value;
    while (size--) *p++ = 0;
    free(value);
}
*/
import "C"

import (
	"encoding/json"
	"errors"
	"unsafe"

	"github.com/mkaand/allmy-remote/internal/agent"
)

func loadLinuxEnrollment() (agent.State, bool, error) {
	var state agent.State
	var failed C.int
	raw := C.enrollment_lookup(&failed)
	if raw != nil {
		defer C.secret_password_free(raw)
	}
	if failed != 0 {
		return state, false, errors.New("Secret Service unavailable or keyring inaccessible")
	}
	if raw == nil {
		return state, false, nil
	}
	n := C.strlen(raw)
	if n == 0 || n > 16384 {
		return state, false, errors.New("invalid protected enrollment")
	}
	data := C.GoBytes(unsafe.Pointer(raw), C.int(n))
	defer clear(data)
	if json.Unmarshal(data, &state) != nil || !state.Valid() {
		return agent.State{}, false, errors.New("invalid protected enrollment")
	}
	return state, true, nil
}

func saveLinuxEnrollment(state agent.State) error {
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
	if C.enrollment_store(raw) == 0 {
		return errors.New("cannot save protected enrollment")
	}
	return nil
}

func clearLinuxEnrollment() error {
	if C.enrollment_clear() == 0 {
		return errors.New("cannot remove protected enrollment")
	}
	return nil
}
