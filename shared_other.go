//go:build !windows

package main

import "log"

func networkPath(string) bool { return false }
func startupError(e error)    { log.Print(e) }
