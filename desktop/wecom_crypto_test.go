package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"testing"
)

func wecomTestEncryptPage(t *testing.T, rawKey []byte, plain []byte, pageNo uint32) []byte {
	t.Helper()
	pk := wecomPageKey(rawKey, pageNo)
	block, err := aes.NewCipher(pk[:])
	if err != nil {
		t.Fatal(err)
	}
	iv := wecomIV(pageNo)
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(out, plain)
	return out
}

func TestWecomPage1RoundTrip(t *testing.T) {
	rawKey := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	page := make([]byte, wecomPageSize)
	copy(page, wecomSQLiteHeader)
	copy(page[16:24], []byte{0x10, 0x00, 0x02, 0x02, 0x00, 0x40, 0x20, 0x20})
	page[100] = 0x0d
	// Encrypt page 1 the way wxSQLite3 stores it: the two halves are encrypted
	// with the same IV, then ciphertext bytes 16..23 are moved to 8..15 and
	// the plaintext header fragment is kept at 16..23.
	pk := wecomPageKey(rawKey, 1)
	block, _ := aes.NewCipher(pk[:])
	iv := wecomIV(1)
	enc := make([]byte, wecomPageSize)
	{
		enc0 := make([]byte, 16)
		cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(enc0, page[:16])
		copy(enc[:16], enc0)
		enc1 := make([]byte, wecomPageSize-16)
		cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(enc1, page[16:])
		copy(enc[16:], enc1)
	}
	frag := append([]byte(nil), page[16:24]...)
	copy(enc[8:16], enc[16:24])
	copy(enc[16:24], frag)

	if !wecomHasPlainHeaderFragment(enc) {
		t.Fatal("plain header fragment not detected")
	}
	if !wecomVerifyKey(rawKey, enc) {
		t.Fatal("verify key failed")
	}
	wrong := append([]byte(nil), rawKey...)
	wrong[0] ^= 0xff
	if wecomVerifyKey(wrong, enc) {
		t.Fatal("wrong key accepted")
	}
	got, err := wecomDecryptPage(rawKey, enc, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, page) {
		t.Fatal("page 1 roundtrip mismatch")
	}

	// page 2 is plain AES-CBC of the whole page
	page2 := bytes.Repeat([]byte{0x42}, wecomPageSize)
	enc2 := wecomTestEncryptPage(t, rawKey, page2, 2)
	got2, err := wecomDecryptPage(rawKey, enc2, 2)
	if err != nil || !bytes.Equal(got2, page2) {
		t.Fatal("page 2 roundtrip mismatch")
	}
}

func wecomTestWAL(t *testing.T, pageSize int, frames [][3]any) []byte {
	t.Helper()
	const magic = 0x377f0682
	wal := make([]byte, 32)
	binary.BigEndian.PutUint32(wal[0:4], magic)
	binary.BigEndian.PutUint32(wal[4:8], 3007000)
	binary.BigEndian.PutUint32(wal[8:12], uint32(pageSize))
	copy(wal[16:24], []byte("gen12345"))
	s1, s2, _ := wecomWALChecksum(wal[:24], false, 0, 0)
	binary.BigEndian.PutUint32(wal[24:28], s1)
	binary.BigEndian.PutUint32(wal[28:32], s2)
	for _, f := range frames {
		pageNo, commit, page := f[0].(uint32), f[1].(uint32), f[2].([]byte)
		header := make([]byte, 24)
		binary.BigEndian.PutUint32(header[0:4], pageNo)
		binary.BigEndian.PutUint32(header[4:8], commit)
		copy(header[8:16], wal[16:24])
		buf := append(append([]byte(nil), header[:8]...), page...)
		s1, s2, _ = wecomWALChecksum(buf, false, s1, s2)
		binary.BigEndian.PutUint32(header[16:20], s1)
		binary.BigEndian.PutUint32(header[20:24], s2)
		wal = append(wal, header...)
		wal = append(wal, page...)
	}
	return wal
}

func TestWecomMergeWAL(t *testing.T) {
	pageSize := wecomPageSize
	main := bytes.Repeat([]byte{0x01}, pageSize*2)
	p1 := bytes.Repeat([]byte{0x11}, pageSize)
	p2 := bytes.Repeat([]byte{0x22}, pageSize)
	p3 := bytes.Repeat([]byte{0x33}, pageSize)
	// frame 1: page 2 (no commit), frame 2: page 1 commit size 2 -> committed
	// {1:p1, 2:p2}; frame 3: uncommitted page 3 (ignored).
	wal := wecomTestWAL(t, pageSize, [][3]any{
		{uint32(2), uint32(0), p2},
		{uint32(1), uint32(2), p1},
		{uint32(2), uint32(0), p3},
	})
	got, err := wecomMergeWAL(main, wal)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), p1...), p2...)
	if !bytes.Equal(got, want) {
		t.Fatalf("merged pages mismatch (len %d vs %d)", len(got), len(want))
	}
	// a frame that is only half written ends the log
	torn := append([]byte(nil), wal...)
	torn[len(torn)-1] ^= 0xff
	if got, err := wecomMergeWAL(main, torn); err != nil || !bytes.Equal(got, want) {
		t.Fatal("torn last frame:", err)
	}
	// no WAL -> main unchanged
	if got, _ := wecomMergeWAL(main, nil); !bytes.Equal(got, main) {
		t.Fatal("nil WAL should return main")
	}
}

func appendProtoField(dst []byte, field int, payload []byte) []byte {
	var tag [10]byte
	n := binary.PutUvarint(tag[:], uint64(field<<3|2))
	dst = append(dst, tag[:n]...)
	var lb [10]byte
	n = binary.PutUvarint(lb[:], uint64(len(payload)))
	dst = append(dst, lb[:n]...)
	return append(dst, payload...)
}

func TestWecomParseCard(t *testing.T) {
	eid := "export/UzFfBgAAxPeAVAwyMEiqjczT4DCCYn98EbfrDtZCPx10bnuvcw"
	preview := "https://channels.weixin.qq.com/finder-preview/pages/feed?eid=" + eid + "&token=0&is_fallback=1"
	var content []byte
	content = appendProtoField(content, 1, []byte(preview))
	content = appendProtoField(content, 2, []byte("https://finder.video.qq.com/cover.jpg"))
	content = appendProtoField(content, 3, []byte("[视频号]测试标题#标签"))
	content = appendProtoField(content, 4, []byte("测试作者"))
	card, ok := wecomParseCard(content)
	if !ok {
		t.Fatal("card not parsed")
	}
	if card.EID != eid || card.Title != "[视频号]测试标题#标签" || card.Nickname != "测试作者" {
		t.Fatalf("unexpected card: %+v", card)
	}
	if _, ok := wecomParseCard([]byte("not a card")); ok {
		t.Fatal("garbage accepted as card")
	}
}
