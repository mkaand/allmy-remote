package main

import "golang.org/x/sys/windows/registry"

const autoUpdateValue = "AutoUpdate"

func readWindowsAutoUpdate(key registry.Key) bool {
	n, typ, err := key.GetIntegerValue(autoUpdateValue)
	return err == nil && typ == registry.DWORD && n == 1
}

func writeWindowsAutoUpdate(key registry.Key, enabled bool) error {
	var value uint32
	if enabled {
		value = 1
	}
	return key.SetDWordValue(autoUpdateValue, value)
}

func loadWindowsAutoUpdate() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, preferenceKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	return readWindowsAutoUpdate(k)
}

func saveWindowsAutoUpdate(enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, preferenceKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return writeWindowsAutoUpdate(k, enabled)
}
