// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ContextZIPName is the one entry of the list a context ZIP is sent as.
const ContextZIPName = "context.zip"

// ZIPFolder lists the ZIP at path as the folder of one context upload.
func ZIPFolder(path string) (*Folder, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s", path)
	}
	root, err := os.OpenRoot(filepath.Dir(real))
	if err != nil {
		return nil, fmt.Errorf("cannot open %s", path)
	}
	refuse := func() (*Folder, error) {
		_ = root.Close()
		return nil, fmt.Errorf("%s: the context ZIP must be a regular file of 1 byte to %d MB", path, MaxZIPBytes>>20)
	}
	name := filepath.Base(real)
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxZIPBytes {
		return refuse()
	}
	file, err := root.Open(name)
	if err != nil {
		return refuse()
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, MaxZIPBytes+1))
	if err != nil || n != info.Size() {
		return refuse()
	}
	digest := [32]byte(hash.Sum(nil))
	return &Folder{List: FolderList{{Path: ContextZIPName, Kind: FolderFile, Size: n, Digest: digest}}, root: root, paths: map[[32]byte]string{digest: name}}, nil
}
