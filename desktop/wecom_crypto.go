package main

// WeCom (macOS) local database crypto: wxSQLite3 AES-128-CBC pages and
// SQLite WAL snapshot merging. Pure Go port of the algorithms validated in
// tzwkb/wecom-agent (wxwork_crypto.py + wal_snapshot.py).

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"syscall"
)

const (
	wecomPageSize = 4096
)

var wecomSQLiteHeader = []byte("SQLite format 3\x00")

// wecomIV reproduces sqlite3mcGenerateInitialVector(pageNo).
func wecomIV(pageNo uint32) [16]byte {
	z := uint64(pageNo) + 1
	var initKey [16]byte
	for i := 0; i < 4; i++ {
		q := z / 52774
		z = 40692*(z-52774*q) - 3791*q
		if int64(z) < 0 {
			z += 2147483399
		}
		binary.LittleEndian.PutUint32(initKey[i*4:], uint32(z))
	}
	return md5.Sum(initKey[:])
}

// wecomPageKey = md5(raw_key || page_no<uint32 LE> || "sAlT").
func wecomPageKey(rawKey []byte, pageNo uint32) [16]byte {
	buf := make([]byte, 0, 24)
	buf = append(buf, rawKey...)
	var n [4]byte
	binary.LittleEndian.PutUint32(n[:], pageNo)
	buf = append(buf, n[:]...)
	buf = append(buf, 's', 'A', 'l', 'T')
	return md5.Sum(buf)
}

// wecomHasPlainHeaderFragment reports whether page 1 keeps the plaintext
// SQLite header fragment at offset 16..23 (new wxSQLite3 AES mode).
func wecomHasPlainHeaderFragment(page []byte) bool {
	if len(page) < 24 {
		return false
	}
	h := page[16:24]
	ps := int(h[0])<<8 | int(h[1])
	if ps == 1 {
		ps = 65536
	}
	return ps >= 512 && ps <= 65536 && ps&(ps-1) == 0 && h[5] == 0x40 && h[6] == 0x20 && h[7] == 0x20
}

// wecomDecryptPage decrypts one 4096-byte database page.
func wecomDecryptPage(rawKey, page []byte, pageNo uint32) ([]byte, error) {
	if len(rawKey) != 16 {
		return nil, errors.New("raw key must be 16 bytes")
	}
	if len(page) != wecomPageSize {
		return nil, fmt.Errorf("page must be %d bytes, got %d", wecomPageSize, len(page))
	}
	pk := wecomPageKey(rawKey, pageNo)
	block, err := aes.NewCipher(pk[:])
	if err != nil {
		return nil, err
	}
	iv := wecomIV(pageNo)
	if pageNo == 1 && wecomHasPlainHeaderFragment(page) {
		frag := page[16:24]
		data := make([]byte, wecomPageSize)
		copy(data, page)
		copy(data[16:24], data[8:16]) // restore the relocated ciphertext block
		ct := data[16:]
		pt := make([]byte, len(ct))
		cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(pt, ct)
		if !bytes.Equal(pt[:8], frag) {
			return nil, errors.New("key validation failed")
		}
		out := make([]byte, wecomPageSize)
		copy(out[:16], wecomSQLiteHeader)
		copy(out[16:], pt)
		return out, nil
	}
	out := make([]byte, len(page))
	cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(out, page)
	return out, nil
}

// wecomVerifyKey fully verifies a candidate key against an encrypted page 1.
func wecomVerifyKey(rawKey, page1 []byte) bool {
	if len(rawKey) != 16 || len(page1) < wecomPageSize {
		return false
	}
	pt, err := wecomDecryptPage(rawKey, page1[:wecomPageSize], 1)
	if err != nil {
		return false
	}
	if !bytes.HasPrefix(pt, wecomSQLiteHeader) || len(pt) < 108 {
		return false
	}
	switch pt[100] {
	case 0x02, 0x05, 0x0a, 0x0d:
		return true
	}
	return false
}

// wecomQuickVerify mirrors validate.c: one MD5 + one AES block for page 1.
func wecomQuickVerify(rawKey, page1 []byte) bool {
	if len(rawKey) != 16 || len(page1) < 32 || !wecomHasPlainHeaderFragment(page1) {
		return false
	}
	frag := page1[16:24]
	var cb [16]byte
	copy(cb[:8], page1[8:16])
	copy(cb[8:], page1[24:32])
	pk := wecomPageKey(rawKey, 1)
	block, err := aes.NewCipher(pk[:])
	if err != nil {
		return false
	}
	var pt [16]byte
	block.Decrypt(pt[:], cb[:])
	iv := wecomIV(1)
	for i := 0; i < 8; i++ {
		if pt[i]^iv[i] != frag[i] {
			return false
		}
	}
	return true
}

// wecomWALChecksum implements the SQLite WAL checksum over 8-byte word pairs.
func wecomWALChecksum(data []byte, bigEndian bool, s1, s2 uint32) (uint32, uint32, error) {
	if len(data)%8 != 0 {
		return 0, 0, errors.New("WAL checksum input must contain pairs of words")
	}
	for i := 0; i < len(data); i += 8 {
		var left, right uint32
		if bigEndian {
			left = binary.BigEndian.Uint32(data[i:])
			right = binary.BigEndian.Uint32(data[i+4:])
		} else {
			left = binary.LittleEndian.Uint32(data[i:])
			right = binary.LittleEndian.Uint32(data[i+4:])
		}
		s1 = s1 + left + s2
		s2 = s2 + right + s1
	}
	return s1, s2, nil
}

// wecomMergeWAL returns the encrypted database pages at the last committed WAL
// transaction (uncommitted trailing frames are ignored).
func wecomMergeWAL(main, wal []byte) ([]byte, error) {
	if len(wal) == 0 {
		return main, nil
	}
	if len(main) < wecomPageSize || len(main)%wecomPageSize != 0 || len(wal) < 32 {
		return nil, errors.New("incomplete main database or WAL header")
	}
	magic := binary.BigEndian.Uint32(wal[0:4])
	version := binary.BigEndian.Uint32(wal[4:8])
	size := binary.BigEndian.Uint32(wal[8:12])
	if (magic != 0x377f0682 && magic != 0x377f0683) || version != 3007000 || size != wecomPageSize {
		return nil, errors.New("unsupported WAL format or page size")
	}
	bigEndian := magic == 0x377f0683
	s1, s2, err := wecomWALChecksum(wal[:24], bigEndian, 0, 0)
	if err != nil {
		return nil, err
	}
	if s1 != binary.BigEndian.Uint32(wal[24:28]) || s2 != binary.BigEndian.Uint32(wal[28:32]) {
		return nil, errors.New("invalid WAL header checksum")
	}
	generation := wal[16:24]
	pending := map[uint32][]byte{}
	committed := map[uint32][]byte{}
	hasCommit := false
	var committedSize uint32
	mainAvailable := uint32(len(main) / wecomPageSize)
	frameSize := wecomPageSize + 24
	for offset := 32; offset+frameSize <= len(wal); offset += frameSize {
		header := wal[offset : offset+24]
		if !bytes.Equal(header[8:16], generation) {
			break // leftover frames from an earlier generation
		}
		pageNo := binary.BigEndian.Uint32(header[0:4])
		commitSize := binary.BigEndian.Uint32(header[4:8])
		if pageNo < 1 || pageNo > 0xfffffffe {
			return nil, errors.New("invalid WAL page number")
		}
		page := wal[offset+24 : offset+frameSize]
		buf := make([]byte, 8+len(page))
		copy(buf, header[:8])
		copy(buf[8:], page)
		s1, s2, err = wecomWALChecksum(buf, bigEndian, s1, s2)
		if err != nil {
			return nil, err
		}
		if s1 != binary.BigEndian.Uint32(header[16:20]) || s2 != binary.BigEndian.Uint32(header[20:24]) {
			return nil, errors.New("invalid WAL frame checksum")
		}
		pending[pageNo] = page
		if commitSize != 0 {
			if commitSize > 0xfffffffe {
				return nil, errors.New("invalid WAL commit size")
			}
			for k, v := range pending {
				committed[k] = v
			}
			pending = map[uint32][]byte{}
			for k := range committed {
				if k > commitSize {
					delete(committed, k)
				}
			}
			committedSize = commitSize
			hasCommit = true
			if commitSize < mainAvailable {
				mainAvailable = commitSize
			}
		}
	}
	if !hasCommit {
		return main, nil
	}
	if committedSize > mainAvailable+uint32(len(committed)) {
		return nil, errors.New("WAL commit grows across missing pages")
	}
	out := make([]byte, 0, int(committedSize)*wecomPageSize)
	for number := uint32(1); number <= committedSize; number++ {
		if page, ok := committed[number]; ok {
			out = append(out, page...)
			continue
		}
		if number > mainAvailable {
			return nil, errors.New("WAL commit is missing a new page")
		}
		start := int(number-1) * wecomPageSize
		out = append(out, main[start:start+wecomPageSize]...)
	}
	return out, nil
}

type fileStamp struct {
	size  int64
	mtime int64
	ino   uint64
}

func wecomFileStamp(path string) (fileStamp, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false
	}
	st := fileStamp{size: info.Size(), mtime: info.ModTime().UnixNano()}
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		st.ino = sys.Ino
	}
	return st, true
}

// wecomReadSnapshot reads main + WAL and returns committed pages, retrying if
// the files change while being read.
func wecomReadSnapshot(dbPath string, attempts int) ([]byte, error) {
	walPath := dbPath + "-wal"
	for i := 0; i < attempts; i++ {
		mainBefore, _ := wecomFileStamp(dbPath)
		walBefore, _ := wecomFileStamp(walPath)
		main, err := os.ReadFile(dbPath)
		if err != nil {
			return nil, err
		}
		wal, err := os.ReadFile(walPath)
		if err != nil {
			wal = nil
		}
		mainAfter, _ := wecomFileStamp(dbPath)
		walAfter, _ := wecomFileStamp(walPath)
		if mainBefore != mainAfter || walBefore != walAfter {
			continue
		}
		return wecomMergeWAL(main, wal)
	}
	return nil, errors.New("main database/WAL changed during snapshot; retry while WeCom is idle")
}

// wecomDecryptDatabase returns the plaintext SQLite database bytes for a
// stable main+WAL snapshot.
func wecomDecryptDatabase(dbPath string, rawKey []byte) ([]byte, error) {
	data, err := wecomReadSnapshot(dbPath, 3)
	if err != nil {
		return nil, err
	}
	if len(data) < wecomPageSize || len(data)%wecomPageSize != 0 {
		return nil, errors.New("incomplete database page")
	}
	plain := bytes.HasPrefix(data, wecomSQLiteHeader)
	if !plain && !wecomVerifyKey(rawKey, data[:wecomPageSize]) {
		return nil, errors.New("key validation failed")
	}
	out := make([]byte, 0, len(data))
	for offset, pageNo := 0, uint32(1); offset < len(data); offset, pageNo = offset+wecomPageSize, pageNo+1 {
		page := data[offset : offset+wecomPageSize]
		if plain {
			out = append(out, page...)
			continue
		}
		pt, err := wecomDecryptPage(rawKey, page, pageNo)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", pageNo, err)
		}
		out = append(out, pt...)
	}
	return out, nil
}
