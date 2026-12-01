//go:build nogui

package main

import "errors"

func runGUI(string) error {
	return errors.New("este build não inclui a interface gráfica (tag nogui); use --cli")
}
