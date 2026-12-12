package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func pathFromOutput(out string) string {
	const marker = "__OR_PATH__"
	_, rest, found := strings.Cut(out, marker)
	if found {
		if path, _, closed := strings.Cut(rest, marker); closed {
			return path
		}
	}
	return ""
}

func fixPath() {
	if runtime.GOOS == "windows" {
		return
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() {
		cmd := exec.CommandContext(ctx, shell, "-ilc", `printf "__OR_PATH__%s__OR_PATH__" "$PATH"`)
		// Descendants can retain stdout after the shell is killed.
		cmd.WaitDelay = 100 * time.Millisecond
		out, _ := cmd.Output()
		result <- pathFromOutput(string(out))
	}()
	select {
	case <-ctx.Done():
	case path := <-result:
		if path == "" {
			return
		}
		seen := make(map[string]bool)
		for _, dir := range filepath.SplitList(path) {
			seen[dir] = true
		}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if !seen[dir] {
				path += string(os.PathListSeparator) + dir
				seen[dir] = true
			}
		}
		_ = os.Setenv("PATH", path)
	}
}
