package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type staged struct {
	path   string
	digest string
	size   int64
	pdf    bool
}

func stageInput(ctx context.Context, path string, stdin io.Reader, dest string, limit int64) (staged, error) {
	if path != "-" {
		return stagePath(ctx, path, dest, limit)
	}
	input, ok := stdin.(*os.File)
	if !ok {
		return stageReader(ctx, stdin, dest, limit)
	}
	info, err := input.Stat()
	if err != nil {
		return staged{}, err
	}
	if info.Mode().IsRegular() {
		return stageReader(ctx, input, dest, limit)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return staged{}, errors.New("standard input must be a file or pipe")
	}
	return stagePipe(ctx, input, dest, limit)
}

func stagePipe(ctx context.Context, input *os.File, dest string, limit int64) (staged, error) {
	fd, err := syscall.Dup(int(input.Fd()))
	if err != nil {
		return staged{}, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return staged{}, err
	}
	output := os.NewFile(uintptr(fd), "evidence stdin")
	defer output.Close()
	stop := context.AfterFunc(ctx, func() { _ = output.SetReadDeadline(time.Now()) })
	defer stop()
	return stageReader(ctx, output, dest, limit)
}

func stagePath(ctx context.Context, path, dest string, limit int64) (staged, error) {
	input, err := openRegular(path)
	if err != nil {
		return staged{}, err
	}
	defer input.Close()
	return stageReader(ctx, input, dest, limit)
}

func openRegular(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("input is not a regular file")
	}
	return openChecked(path)
}

// The path can be replaced between Lstat and open, so the opened file is checked again.
func openChecked(path string) (*os.File, error) {
	input, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		input.Close()
		return nil, errors.New("input changed while opening")
	}
	return input, nil
}

type fingerprint struct {
	path string
	sum  string
}

type snapshots []fingerprint

func snapshot(ctx context.Context, paths ...string) (snapshots, error) {
	result := make(snapshots, 0, len(paths))
	for _, name := range paths {
		if name == "" {
			continue
		}
		sum, err := fingerprintFile(ctx, name)
		if err != nil {
			return nil, err
		}
		result = append(result, fingerprint{path: name, sum: sum})
	}
	return result, nil
}

func (files snapshots) unchanged(ctx context.Context) bool {
	for _, file := range files {
		sum, err := fingerprintFile(ctx, file.path)
		if err != nil || sum != file.sum {
			return false
		}
	}
	return true
}

func fingerprintFile(ctx context.Context, path string) (string, error) {
	file, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	size, err := io.Copy(h, io.LimitReader(file, maxInput+1))
	if err != nil || size > maxInput || ctx.Err() != nil {
		return "", errors.New("cannot fingerprint staged file")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func stageOptional(ctx context.Context, path, dest string, limit int64) (staged, error) {
	if path == "" {
		return staged{}, nil
	}
	return stagePath(ctx, path, dest, limit)
}

func stageManifest(ctx context.Context, path, explicit, dest string, limit int64) (staged, error) {
	if path != "-" {
		candidates := []string{path + ".c2pa", strings.TrimSuffix(path, filepath.Ext(path)) + ".c2pa"}
		for _, candidate := range slices.Compact(candidates) {
			if candidate == path {
				continue
			}
			file, err := stagePath(ctx, candidate, dest, limit)
			if !errors.Is(err, os.ErrNotExist) {
				return file, err
			}
		}
	}
	return stageOptional(ctx, explicit, dest, limit)
}

func stageReader(ctx context.Context, src io.Reader, dest string, limit int64) (staged, error) {
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return staged{}, err
	}
	data, err := copyEvidence(src, file, limit)
	finish := file.Close()
	if err != nil || finish != nil || ctx.Err() != nil {
		os.Remove(dest)
		return staged{}, errors.New("input unavailable, canceled, or too large")
	}
	data.path = dest
	return data, nil
}

func copyEvidence(src io.Reader, dst io.Writer, limit int64) (staged, error) {
	h := sha256.New()
	writer := io.MultiWriter(dst, h)
	input := io.LimitReader(src, limit+1)
	var header [5]byte
	count, err := io.ReadFull(io.TeeReader(input, writer), header[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return staged{}, err
	}
	size, err := io.Copy(writer, input)
	size += int64(count)
	if err != nil || size > limit {
		return staged{}, errors.New("input unavailable or too large")
	}
	return staged{size: size, digest: hex.EncodeToString(h.Sum(nil)), pdf: bytes.Equal(header[:count], []byte("%PDF-"))}, nil
}
