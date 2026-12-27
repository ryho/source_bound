package app

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"

	bookpkg "sourcebound/internal/book"
)

const usage = "usage: sourcebound recover-book --zip OUTPUT.zip CALIBRATION CONTENTS... SCANS...\n       sourcebound serve [ADDRESS]"

// Publish a complete output only if the destination does not already exist.
func saveNew(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sourcebound-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(tmp.Name(), path)
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "lambda" {
		return serveLambda()
	}
	if len(args) > 0 && args[0] == "recover-book" {
		if len(args) > 1 && args[1] == "--zip" {
			if len(args) < 6 {
				return errors.New(usage)
			}
			calibration, err := bookpkg.OpenScan(args[3])
			if err != nil {
				return err
			}
			scans := args[4:]
			data, err := bookpkg.RecoverBookZIP(calibration, len(scans), func(i int) (image.Image, error) {
				return bookpkg.OpenScan(scans[i])
			})
			if err != nil {
				return err
			}
			return saveNew(args[2], data)
		}

	}
	if len(args) > 0 && args[0] == "serve" {
		switch len(args) {
		case 1:
			return serve("127.0.0.1:8080")
		case 2:
			if args[1] != "" {
				return serve(args[1])
			}
		}
		return errors.New(usage)
	}
	return errors.New(usage)
}

func Main() {
	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		if err := serveLambda(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "-h" || os.Args[1] == "--help") {
		fmt.Println(usage)
		return
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
