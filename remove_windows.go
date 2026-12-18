package main

import (
	"errors"
	"os"
)

// The Windows package is a receiver. It never deletes an archive or source.
func removeExact(root *os.Root, local, mark string, line []byte, id string) (bool, string, error) {
	return false, "", errors.New("Windows 接收端不支持清理源文件")
}
func roomForPacket(n int64) error { return nil }
