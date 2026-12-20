package main

import "errors"

func signalResidents([]string, string) error {
	return errors.New("signalling nested processes is Linux-only")
}
