package main

import (
	"golang.org/x/sys/unix"
	"runtime"
	"testing"
)

func TestSocketPolicy(t *testing.T) {
	// A locked thread exits with its goroutine so the filter cannot leak to other tests.
	runtime.LockOSThread()
	if err := restrict(); err != nil {
		t.Fatal(err)
	}
	for _, family := range []int{unix.AF_INET, unix.AF_INET6, unix.AF_UNIX} {
		fd, err := unix.Socket(family, unix.SOCK_STREAM, 0)
		if err == nil {
			unix.Close(fd)
		}
		if family == unix.AF_UNIX && err != nil || family != unix.AF_UNIX && err != unix.EPERM {
			t.Fatalf("family %d: %v", family, err)
		}
	}
}
