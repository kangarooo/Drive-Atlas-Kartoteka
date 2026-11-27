//go:build !(linux && (amd64 || arm64))

package diskcheck

func dropCache(p string) {}
