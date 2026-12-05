package install_test

import "syscall"

// noTTYAttr detaches the process from any controlling terminal.
func noTTYAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
