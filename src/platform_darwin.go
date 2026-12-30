package main

import (
	"os"
	"os/exec"
)

// Test harness only. Use synthetic streams and no real credentials on Darwin.
func protect(data []byte) ([]byte, error)   { return data, nil }
func unprotect(data []byte) ([]byte, error) { return data, nil }
func setupJob() error                       { return nil }
func prepCmd(cmd *exec.Cmd)                 {}
func launchPage(address string)             {}
func localVolume(root string) bool          { return root == "/" }
func isCaptionLink(fi os.FileInfo) bool     { return fi.Mode()&os.ModeSymlink != 0 }

func launchError(code int) {}
func confirmResume() bool  { return false }
func openGuard()           {}

func serviceCommand(args []string) (bool, int) { return false, 0 }
