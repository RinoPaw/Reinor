//go:build !android

package main

import "os"

func publishNoReplace(from, to string) error { return os.Link(from, to) }
