package main

import (
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
)

const usage = "usage: sourcebound render SOURCE OUTPUT.pdf\n       sourcebound recover SCAN OUTPUT\n       sourcebound recover-book CALIBRATION SHA256 OUTPUT SCAN...\n       sourcebound serve [ADDRESS]"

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
		if len(args) < 5 {
			return errors.New(usage)
		}
		data, err := recoverBookFile(args[1], args[2], args[4:])
		if err != nil {
			return err
		}
		return saveNew(args[3], data)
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
	if len(args) != 3 || (args[0] != "render" && args[0] != "recover") {
		return errors.New(usage)
	}
	input, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer input.Close()
	var data []byte
	switch args[0] {
	case "render":
		source, err := io.ReadAll(io.LimitReader(input, maxSourceBytes+1))
		if err != nil {
			return err
		}
		if len(source) > maxSourceBytes {
			return fmt.Errorf("source file exceeds %d bytes", maxSourceBytes)
		}
		data, err = render(filepath.Base(args[1]), source)
		if err != nil {
			return err
		}
	case "recover":
		scan, _, err := image.Decode(input)
		if err != nil {
			return fmt.Errorf("read scan: %w", err)
		}
		data, err = recoverPage(scan)
		if err != nil {
			return err
		}
	}
	return saveNew(args[2], data)
}

func main() {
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
