//go:build !linux

package main

import "sync"

// 只為了能在開發用的電腦上跑測試

var testLock sync.Mutex

func matchOwner(dir, file string) error { return nil }

func lockFile(path, dir string) (func(), error) {
	testLock.Lock()
	return testLock.Unlock, nil
}
