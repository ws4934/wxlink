package main

// WeCom (macOS) Channels share card payload parser.
//
// Video cards are stored in MESSAGE with content_type = 13. `content` is a
// protobuf-like payload whose top-level length-delimited fields are:
//
//	1  preview URL  https://channels.weixin.qq.com/finder-preview/pages/feed?eid=export/...
//	2  cover image URL
//	3  title        "[视频号]<description>"
//	4  channel name
//	153 nested blob (unused)
//
// The `eid` (export/...) is what the local Channels tool needs to resolve the
// numeric object id and then the sph short link.

import (
	"bytes"
	"regexp"
	"strings"
)

type wecomCard struct {
	EID        string
	Title      string
	Nickname   string
	Cover      string
	PreviewURL string
}

var wecomEIDPattern = regexp.MustCompile(`[?&]eid=([^&\s"']+)`)
var wecomEIDBytesPattern = regexp.MustCompile(`eid=(export/[A-Za-z0-9_\-]+)`)

func wecomReadVarint(buf []byte, i int) (uint64, int, bool) {
	var x uint64
	var shift uint
	for i < len(buf) {
		b := buf[i]
		i++
		x |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return x, i, true
		}
		shift += 7
		if shift > 63 {
			return 0, i, false
		}
	}
	return 0, i, false
}

// wecomProtoFields returns top-level length-delimited fields keyed by number.
func wecomProtoFields(buf []byte) map[int][]byte {
	out := map[int][]byte{}
	i := 0
	for i < len(buf) {
		tag, next, ok := wecomReadVarint(buf, i)
		if !ok {
			break
		}
		i = next
		field, wire := int(tag>>3), int(tag&7)
		switch wire {
		case 0:
			_, next, ok = wecomReadVarint(buf, i)
			if !ok {
				return out
			}
			i = next
		case 2:
			length, next, ok := wecomReadVarint(buf, i)
			if !ok || length > uint64(len(buf)-next) {
				return out
			}
			i = next
			out[field] = buf[i : i+int(length)]
			i += int(length)
		case 5:
			if i+4 > len(buf) {
				return out
			}
			i += 4
		case 1:
			if i+8 > len(buf) {
				return out
			}
			i += 8
		default:
			return out
		}
	}
	return out
}

// wecomParseCard extracts the Channels card fields. ok is false when the
// payload carries no export/... eid.
func wecomParseCard(content []byte) (wecomCard, bool) {
	var card wecomCard
	if len(content) == 0 {
		return card, false
	}
	fields := wecomProtoFields(content)
	card.PreviewURL = strings.TrimSpace(string(fields[1]))
	card.Cover = strings.TrimSpace(string(fields[2]))
	card.Title = strings.TrimSpace(string(fields[3]))
	card.Nickname = strings.TrimSpace(string(fields[4]))

	eid := ""
	if m := wecomEIDPattern.FindStringSubmatch(card.PreviewURL); len(m) == 2 {
		eid = unescapeQueryValue(m[1])
	}
	if !strings.HasPrefix(eid, "export/") {
		if m := wecomEIDBytesPattern.FindSubmatch(content); len(m) == 2 {
			eid = string(m[1])
		}
	}
	if !strings.HasPrefix(eid, "export/") {
		return card, false
	}
	card.EID = eid
	return card, true
}

func unescapeQueryValue(s string) string {
	// minimal percent-decoding; eids are usually literal but may be encoded
	var b bytes.Buffer
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := unhex(s[i+1])
			lo, ok2 := unhex(s[i+2])
			if ok1 && ok2 {
				b.WriteByte(hi<<4 | lo)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
