//go:build !nogui

package main

import "splitvideo/internal/ui"

func runGUI(version string) error {
	ui.Run(version)
	return nil
}
