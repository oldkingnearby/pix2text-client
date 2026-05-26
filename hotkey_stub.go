//go:build !windows

package main

func RegisterClipboardHotkey(label string, callback func()) (func(), error) {
	return func() {}, nil
}
