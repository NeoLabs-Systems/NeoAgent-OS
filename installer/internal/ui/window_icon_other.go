//go:build !cgo || (!darwin && !linux)

package ui

func applyWindowIcon(_ []byte) {}
