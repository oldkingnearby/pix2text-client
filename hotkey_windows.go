//go:build windows

package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	modAlt     = 0x0001
	modControl = 0x0002
	wmHotkey   = 0x0312
	vkM        = 0x4D
	hotkeyID   = 0x5042
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procRegisterHotKey   = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey = user32.NewProc("UnregisterHotKey")
	procGetMessageW      = user32.NewProc("GetMessageW")
)

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct {
		X int32
		Y int32
	}
}

func RegisterClipboardHotkey(label string, callback func()) (func(), error) {
	errCh := make(chan error, 1)
	done := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		ok, _, err := procRegisterHotKey.Call(0, uintptr(hotkeyID), uintptr(modControl|modAlt), uintptr(vkM))
		if ok == 0 {
			errCh <- fmt.Errorf("register hotkey %s failed: %v", label, err)
			return
		}
		defer procUnregisterHotKey.Call(0, uintptr(hotkeyID))
		errCh <- nil

		var msg winMsg
		for {
			select {
			case <-done:
				return
			default:
			}
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(ret) <= 0 {
				return
			}
			if msg.Message == wmHotkey && msg.WParam == hotkeyID {
				go callback()
			}
		}
	}()

	if err := <-errCh; err != nil {
		return nil, err
	}

	return func() {
		close(done)
		procUnregisterHotKey.Call(0, uintptr(hotkeyID))
	}, nil
}
