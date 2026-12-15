//go:build windows

package cacheddownloader

import "archive/tar"

func setTarXattrs(_ string, _ *tar.Header) error { return nil }
