// Package zim implements a small read-only reader for the ZIM archive format.
// It is intentionally limited to what the importer needs: directory entries,
// metadata and blob clusters compressed with zstd, xz, bzip2 or zlib.
package zim

import (
	"bytes"
	"compress/bzip2"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

const magicNumber = 72173914

type Archive struct {
	f             *os.File
	size          int64
	major, minor  uint16
	articleCount  uint32
	clusterCount  uint32
	urlPtrPos     uint64
	clusterPtrPos uint64
	mimeListPos   uint64
	checksumPos   uint64
	mimes         []string

	zstdDec *zstd.Decoder

	mu       sync.Mutex
	cache    map[uint32]clusterData
	cacheOrd []uint32
}

type clusterData struct {
	info uint8
	data []byte
}

type Entry struct {
	Path      string
	Title     string
	Namespace byte
	MIMEType  string
	Cluster   uint32
	Blob      uint32
	Redirect  bool
}

func Open(path string) (*Archive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	a := &Archive{f: f, size: fi.Size(), cache: make(map[uint32]clusterData)}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		f.Close()
		return nil, err
	}
	a.zstdDec = dec
	if err := a.readHeader(); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.readMimes(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *Archive) Close() error {
	if a.zstdDec != nil {
		a.zstdDec.Close()
	}
	return a.f.Close()
}

func (a *Archive) ArticleCount() uint32 { return a.articleCount }
func (a *Archive) ClusterCount() uint32 { return a.clusterCount }
func (a *Archive) Version() string      { return fmt.Sprintf("%d.%d", a.major, a.minor) }

func (a *Archive) readHeader() error {
	h := make([]byte, 80)
	if _, err := io.ReadFull(a.f, h); err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(h[0:4]) != magicNumber {
		return errors.New("not a ZIM file")
	}
	a.major = binary.LittleEndian.Uint16(h[4:6])
	a.minor = binary.LittleEndian.Uint16(h[6:8])
	if a.major < 5 || a.major > 6 {
		return fmt.Errorf("unsupported ZIM version %d.%d", a.major, a.minor)
	}
	a.articleCount = binary.LittleEndian.Uint32(h[24:28])
	a.clusterCount = binary.LittleEndian.Uint32(h[28:32])
	a.urlPtrPos = binary.LittleEndian.Uint64(h[32:40])
	a.clusterPtrPos = binary.LittleEndian.Uint64(h[48:56])
	a.mimeListPos = binary.LittleEndian.Uint64(h[56:64])
	a.checksumPos = binary.LittleEndian.Uint64(h[72:80])
	if a.checksumPos == 0 || a.checksumPos > uint64(a.size) {
		a.checksumPos = uint64(a.size)
	}
	return nil
}

func (a *Archive) readMimes() error {
	a.mimes = nil
	off := int64(a.mimeListPos)
	for off < a.size {
		s, n, err := a.readCString(off)
		if err != nil {
			return err
		}
		off += int64(n)
		if s == "" {
			return nil
		}
		a.mimes = append(a.mimes, s)
	}
	return nil
}

func (a *Archive) readCString(off int64) (string, int, error) {
	const max = 1 << 20
	buf := make([]byte, 4096)
	var out []byte
	for len(out) < max {
		n, err := a.f.ReadAt(buf, off+int64(len(out)))
		if n == 0 && err != nil {
			return "", 0, err
		}
		if idx := bytes.IndexByte(buf[:n], 0); idx >= 0 {
			out = append(out, buf[:idx]...)
			return string(out), len(out) + 1, nil
		}
		out = append(out, buf[:n]...)
		if err != nil {
			return "", 0, err
		}
	}
	return "", 0, errors.New("ZIM string too large")
}

func (a *Archive) readAt(off uint64, n int) ([]byte, error) {
	if off+uint64(n) > uint64(a.size) {
		return nil, io.ErrUnexpectedEOF
	}
	b := make([]byte, n)
	_, err := a.f.ReadAt(b, int64(off))
	return b, err
}

func (a *Archive) urlPointer(idx uint32) (uint64, error) {
	b, err := a.readAt(a.urlPtrPos+uint64(idx)*8, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (a *Archive) clusterPointer(idx uint32) (uint64, error) {
	b, err := a.readAt(a.clusterPtrPos+uint64(idx)*8, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (a *Archive) EntryAt(idx uint32) (Entry, error) {
	off, err := a.urlPointer(idx)
	if err != nil {
		return Entry{}, err
	}
	return a.EntryAtOffset(off)
}

func (a *Archive) EntryAtOffset(off uint64) (Entry, error) {
	fixed, err := a.readAt(off, 16)
	if err != nil {
		return Entry{}, err
	}
	mimeIdx := binary.LittleEndian.Uint16(fixed[0:2])
	// parameterLen := fixed[2]
	ns := fixed[3]
	cluster := binary.LittleEndian.Uint32(fixed[8:12])
	blob := binary.LittleEndian.Uint32(fixed[12:16])
	if mimeIdx == 0xffff {
		return Entry{Namespace: ns, Redirect: true}, nil
	}
	if mimeIdx == 0xfffe || mimeIdx == 0xfffd {
		return Entry{}, nil
	}
	urlStr, n, err := a.readCString(int64(off) + 16)
	if err != nil {
		return Entry{}, err
	}
	title, _, err := a.readCString(int64(off) + 16 + int64(n))
	if err != nil {
		return Entry{}, err
	}
	mime := ""
	if int(mimeIdx) < len(a.mimes) {
		mime = a.mimes[mimeIdx]
	}
	return Entry{Path: urlStr, Title: title, Namespace: ns, MIMEType: mime, Cluster: cluster, Blob: blob}, nil
}

func (a *Archive) Iterate(fn func(Entry) error) error {
	for i := uint32(0); i < a.articleCount; i++ {
		e, err := a.EntryAt(i)
		if err != nil {
			return err
		}
		if e.Redirect {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (a *Archive) metadata() (map[string]string, error) {
	out := make(map[string]string)
	err := a.Iterate(func(e Entry) error {
		if e.Namespace != 'M' {
			return nil
		}
		b, err := a.Content(e)
		if err != nil {
			return nil
		}
		key := e.Path
		key = strings.TrimPrefix(key, "M/")
		if e.Title != "" {
			key = e.Title
		}
		out[key] = string(b)
		return nil
	})
	return out, err
}

func (a *Archive) Metadata() (map[string]string, error) { return a.metadata() }

func (a *Archive) Content(e Entry) ([]byte, error) {
	cluster, err := a.cluster(e.Cluster)
	if err != nil {
		return nil, err
	}
	offSize := 4
	if cluster.info&16 != 0 {
		offSize = 8
	}
	data := cluster.data
	blob := int(e.Blob)
	startOff := blob * offSize
	endOff := startOff + offSize
	if endOff+offSize > len(data) {
		return nil, errors.New("blob offset outside cluster")
	}
	var start, end uint64
	if offSize == 4 {
		start = uint64(binary.LittleEndian.Uint32(data[startOff : startOff+4]))
		end = uint64(binary.LittleEndian.Uint32(data[endOff : endOff+4]))
	} else {
		start = binary.LittleEndian.Uint64(data[startOff : startOff+8])
		end = binary.LittleEndian.Uint64(data[endOff : endOff+8])
	}
	if start > end || end > uint64(len(data)) {
		return nil, errors.New("invalid blob range")
	}
	out := make([]byte, end-start)
	copy(out, data[start:end])
	return out, nil
}

func (a *Archive) cluster(idx uint32) (clusterData, error) {
	a.mu.Lock()
	if b, ok := a.cache[idx]; ok {
		a.mu.Unlock()
		return b, nil
	}
	a.mu.Unlock()
	if idx >= a.clusterCount {
		return clusterData{}, errors.New("cluster index out of range")
	}
	start, err := a.clusterPointer(idx)
	if err != nil {
		return clusterData{}, err
	}
	end := a.checksumPos
	if idx+1 < a.clusterCount {
		if p, err := a.clusterPointer(idx + 1); err == nil {
			end = p
		}
	}
	if end <= start+1 {
		return clusterData{}, errors.New("invalid cluster bounds")
	}
	info, err := a.readAt(start, 1)
	if err != nil {
		return clusterData{}, err
	}
	raw, err := a.readAt(start+1, int(end-start-1))
	if err != nil {
		return clusterData{}, err
	}
	data, err := a.decompress(info[0]&0x0f, raw)
	if err != nil {
		return clusterData{}, err
	}
	cd := clusterData{info: info[0], data: data}
	a.mu.Lock()
	a.cache[idx] = cd
	a.cacheOrd = append(a.cacheOrd, idx)
	for len(a.cacheOrd) > 8 {
		delete(a.cache, a.cacheOrd[0])
		a.cacheOrd = a.cacheOrd[1:]
	}
	a.mu.Unlock()
	return cd, nil
}

func (a *Archive) decompress(kind uint8, raw []byte) ([]byte, error) {
	switch kind {
	case 0, 1:
		return raw, nil
	case 2:
		r, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	case 3:
		return io.ReadAll(bzip2.NewReader(bytes.NewReader(raw)))
	case 4:
		r, err := xz.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(r)
	case 5:
		return a.zstdDec.DecodeAll(raw, nil)
	default:
		return nil, fmt.Errorf("unsupported ZIM cluster compression %d", kind)
	}
}
