package auth

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/kokardy/postoffice.nvim/cli/internal/vars"
)

const (
	ntlmFlagNegotiateUnicode       uint32 = 0x00000001
	ntlmFlagNegotiateOEM           uint32 = 0x00000002
	ntlmFlagRequestTarget          uint32 = 0x00000004
	ntlmFlagNegotiateNTLM          uint32 = 0x00000200
	ntlmFlagNegotiateAlwaysSign    uint32 = 0x00008000
	ntlmFlagNegotiateExtendedSec   uint32 = 0x00080000
	ntlmFlagNegotiateTargetInfo    uint32 = 0x00800000
	ntlmFlagNegotiate128           uint32 = 0x20000000
	ntlmFlagNegotiate56            uint32 = 0x80000000
	ntlmSignature                         = "NTLMSSP\x00"
	windowsEpochOffsetHundredNanos        = uint64(116444736000000000)
)

// NTLMChallenge は Type 2 チャレンジメッセージの解析結果を表す。
type NTLMChallenge struct {
	ServerChallenge [8]byte
	Flags           uint32
	TargetName      string
	TargetInfo      []byte
	Timestamp       []byte
}

func applyNTLM(cfg *Config, r *vars.Resolver, _ RequestContext) (*Applied, error) {
	username, uSec := expandParam(r, cfg.Params["username"])
	password, _ := expandParam(r, cfg.Params["password"])
	_, _ = expandParam(r, cfg.Params["domain"])
	_, _ = expandParam(r, cfg.Params["workstation"])

	addSecret(r, password)
	if uSec {
		addSecret(r, username)
	}
	// NTLM は 401 Type 1 -> Type 2 -> Type 3 ハンドシェイクが必要なためここでは適用しない
	return nil, nil
}

// BuildNTLMType1Message は NTLM Type 1 (Negotiate) メッセージの Base64 文字列を返す。
func BuildNTLMType1Message() string {
	flags := ntlmFlagNegotiateUnicode |
		ntlmFlagNegotiateOEM |
		ntlmFlagRequestTarget |
		ntlmFlagNegotiateNTLM |
		ntlmFlagNegotiateAlwaysSign |
		ntlmFlagNegotiateExtendedSec |
		ntlmFlagNegotiate128 |
		ntlmFlagNegotiate56

	var buf [32]byte
	copy(buf[0:8], ntlmSignature)
	binary.LittleEndian.PutUint32(buf[8:12], 1)
	binary.LittleEndian.PutUint32(buf[12:16], flags)
	// DomainNameFields (16..23) と WorkstationFields (24..31) は空
	binary.LittleEndian.PutUint32(buf[20:24], 32)
	binary.LittleEndian.PutUint32(buf[28:32], 32)
	return base64.StdEncoding.EncodeToString(buf[:])
}

// ParseNTLMType2Message は Base64 エンコードされた NTLM Type 2 (Challenge) メッセージを解析する。
func ParseNTLMType2Message(b64 string) (*NTLMChallenge, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("ntlm: Type 2 メッセージの Base64 デコードに失敗しました: %w", err)
	}
	return ParseNTLMType2(raw)
}

// ParseNTLMType2 は生の NTLM Type 2 (Challenge) バイト列を解析する。
func ParseNTLMType2(msg []byte) (*NTLMChallenge, error) {
	if len(msg) < 32 {
		return nil, errors.New("ntlm: Type 2 メッセージ長が不足しています")
	}
	if string(msg[0:8]) != ntlmSignature {
		return nil, errors.New("ntlm: 不正な NTLMSSP シグネチャです")
	}
	if binary.LittleEndian.Uint32(msg[8:12]) != 2 {
		return nil, errors.New("ntlm: Type 2 メッセージではありません")
	}

	ch := &NTLMChallenge{
		Flags: binary.LittleEndian.Uint32(msg[20:24]),
	}
	copy(ch.ServerChallenge[:], msg[24:32])

	tNameLen := int(binary.LittleEndian.Uint16(msg[12:14]))
	tNameOff := int(binary.LittleEndian.Uint32(msg[16:20]))
	if tNameLen > 0 && tNameOff >= 32 && tNameOff+tNameLen <= len(msg) {
		rawName := msg[tNameOff : tNameOff+tNameLen]
		if ch.Flags&ntlmFlagNegotiateUnicode != 0 {
			ch.TargetName = decodeUTF16LE(rawName)
		} else {
			ch.TargetName = string(rawName)
		}
	}

	if len(msg) >= 48 && (ch.Flags&ntlmFlagNegotiateTargetInfo != 0) {
		tInfoLen := int(binary.LittleEndian.Uint16(msg[40:42]))
		tInfoOff := int(binary.LittleEndian.Uint32(msg[44:48]))
		if tInfoLen > 0 && tInfoOff >= 48 && tInfoOff+tInfoLen <= len(msg) {
			ch.TargetInfo = append([]byte(nil), msg[tInfoOff:tInfoOff+tInfoLen]...)
			ch.Timestamp = extractAVTimestamp(ch.TargetInfo)
		}
	}

	return ch, nil
}

// BuildNTLMType3Message は Type 2 チャレンジに対する NTLMv2 Type 3 (Authenticate) メッセージの Base64 文字列を返す。
func BuildNTLMType3Message(ch *NTLMChallenge, username, password, domain, workstation string, now time.Time, clientChallenge []byte) (string, error) {
	if ch == nil {
		return "", errors.New("ntlm: challenge が nil です")
	}
	if domain == "" {
		if idx := strings.Index(username, `\`); idx > 0 {
			domain = username[:idx]
			username = username[idx+1:]
		}
	}

	var cc [8]byte
	if len(clientChallenge) == 8 {
		copy(cc[:], clientChallenge)
	} else {
		if _, err := rand.Read(cc[:]); err != nil {
			binary.LittleEndian.PutUint64(cc[:], uint64(now.UnixNano()))
		}
	}

	// NTOWFv2(Passwd, User, UserDom) = HMAC_MD5(MD4(UNICODE(Passwd)), UNICODE(Upper(User) + UserDom))
	ntHash := md4Sum(encodeUTF16LE(password))
	identity := encodeUTF16LE(strings.ToUpper(username) + domain)
	ntowfv2 := hmacMD5(ntHash[:], identity)

	// LMv2 = HMAC_MD5(NTOWFv2, ServerChallenge || ClientChallenge) || ClientChallenge
	lmInput := make([]byte, 0, 16)
	lmInput = append(lmInput, ch.ServerChallenge[:]...)
	lmInput = append(lmInput, cc[:]...)
	lmProof := hmacMD5(ntowfv2, lmInput)
	lmResp := make([]byte, 0, 24)
	lmResp = append(lmResp, lmProof...)
	lmResp = append(lmResp, cc[:]...)

	// Timestamp (MsvAvTimestamp があればそれを優先)
	var tsBytes [8]byte
	if len(ch.Timestamp) == 8 {
		copy(tsBytes[:], ch.Timestamp)
	} else {
		ft := uint64(now.UTC().UnixNano()/100) + windowsEpochOffsetHundredNanos
		binary.LittleEndian.PutUint64(tsBytes[:], ft)
	}

	targetInfo := ch.TargetInfo
	if len(targetInfo) == 0 {
		targetInfo = []byte{0, 0, 0, 0} // MsvAvEOL
	}

	// NTLMv2 Temp Blob
	tempBlob := make([]byte, 0, 28+len(targetInfo)+4)
	tempBlob = append(tempBlob, 0x01, 0x01, 0x00, 0x00) // RespType, HiRespType, Reserved1
	tempBlob = append(tempBlob, 0x00, 0x00, 0x00, 0x00) // Reserved2
	tempBlob = append(tempBlob, tsBytes[:]...)
	tempBlob = append(tempBlob, cc[:]...)
	tempBlob = append(tempBlob, 0x00, 0x00, 0x00, 0x00) // Reserved3
	tempBlob = append(tempBlob, targetInfo...)
	tempBlob = append(tempBlob, 0x00, 0x00, 0x00, 0x00) // Reserved4

	ntInput := make([]byte, 0, 8+len(tempBlob))
	ntInput = append(ntInput, ch.ServerChallenge[:]...)
	ntInput = append(ntInput, tempBlob...)
	ntProof := hmacMD5(ntowfv2, ntInput)

	ntResp := make([]byte, 0, len(ntProof)+len(tempBlob))
	ntResp = append(ntResp, ntProof...)
	ntResp = append(ntResp, tempBlob...)

	domainBytes := encodeUTF16LE(domain)
	userBytes := encodeUTF16LE(username)
	wsBytes := encodeUTF16LE(workstation)

	const headerLen = 64
	domainOff := headerLen
	userOff := domainOff + len(domainBytes)
	wsOff := userOff + len(userBytes)
	lmOff := wsOff + len(wsBytes)
	ntOff := lmOff + len(lmResp)
	totalLen := ntOff + len(ntResp)

	out := make([]byte, totalLen)
	copy(out[0:8], ntlmSignature)
	binary.LittleEndian.PutUint32(out[8:12], 3)

	putSecBuf(out[12:20], len(lmResp), lmOff)
	putSecBuf(out[20:28], len(ntResp), ntOff)
	putSecBuf(out[28:36], len(domainBytes), domainOff)
	putSecBuf(out[36:44], len(userBytes), userOff)
	putSecBuf(out[44:52], len(wsBytes), wsOff)
	putSecBuf(out[52:60], 0, totalLen)

	flags := (ch.Flags &^ ntlmFlagNegotiateOEM) | ntlmFlagNegotiateUnicode | ntlmFlagNegotiateNTLM | ntlmFlagNegotiateExtendedSec
	binary.LittleEndian.PutUint32(out[60:64], flags)

	copy(out[domainOff:], domainBytes)
	copy(out[userOff:], userBytes)
	copy(out[wsOff:], wsBytes)
	copy(out[lmOff:], lmResp)
	copy(out[ntOff:], ntResp)

	return base64.StdEncoding.EncodeToString(out), nil
}

func putSecBuf(dst []byte, length, offset int) {
	binary.LittleEndian.PutUint16(dst[0:2], uint16(length))
	binary.LittleEndian.PutUint16(dst[2:4], uint16(length))
	binary.LittleEndian.PutUint32(dst[4:8], uint32(offset))
}

func extractAVTimestamp(targetInfo []byte) []byte {
	i := 0
	for i+4 <= len(targetInfo) {
		avID := binary.LittleEndian.Uint16(targetInfo[i : i+2])
		avLen := int(binary.LittleEndian.Uint16(targetInfo[i+2 : i+4]))
		i += 4
		if avID == 0 { // MsvAvEOL
			break
		}
		if i+avLen > len(targetInfo) {
			break
		}
		if avID == 7 && avLen == 8 { // MsvAvTimestamp
			ts := make([]byte, 8)
			copy(ts, targetInfo[i:i+8])
			return ts
		}
		i += avLen
	}
	return nil
}

func encodeUTF16LE(s string) []byte {
	if s == "" {
		return nil
	}
	units := utf16.Encode([]rune(s))
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}

func decodeUTF16LE(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(units))
}

func hmacMD5(key, data []byte) []byte {
	m := hmac.New(md5.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}

// md4Sum は RFC 1320 準拠の純 Go MD4 ダイジェストを計算する。
func md4Sum(data []byte) [16]byte {
	var msg bytes.Buffer
	msg.Write(data)
	msg.WriteByte(0x80)
	for msg.Len()%64 != 56 {
		msg.WriteByte(0x00)
	}
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(data))*8)
	msg.Write(lenBuf[:])

	buf := msg.Bytes()
	var a, b, c, d uint32 = 0x67452301, 0xefcdab89, 0x98badcfe, 0x10325476
	r2Idx := [16]int{0, 4, 8, 12, 1, 5, 9, 13, 2, 6, 10, 14, 3, 7, 11, 15}
	r3Idx := [16]int{0, 8, 4, 12, 2, 10, 6, 14, 1, 9, 5, 13, 3, 11, 7, 15}
	r1Shift := [4]int{3, 7, 11, 19}
	r2Shift := [4]int{3, 5, 9, 13}
	r3Shift := [4]int{3, 9, 11, 15}

	for off := 0; off < len(buf); off += 64 {
		var x [16]uint32
		for i := 0; i < 16; i++ {
			x[i] = binary.LittleEndian.Uint32(buf[off+i*4:])
		}
		aa, bb, cc, dd := a, b, c, d

		for i := 0; i < 16; i++ {
			f := (b & c) | (^b & d)
			t := bits.RotateLeft32(a+f+x[i], r1Shift[i%4])
			a, b, c, d = d, t, b, c
		}
		for i := 0; i < 16; i++ {
			g := (b & c) | (b & d) | (c & d)
			t := bits.RotateLeft32(a+g+x[r2Idx[i]]+0x5a827999, r2Shift[i%4])
			a, b, c, d = d, t, b, c
		}
		for i := 0; i < 16; i++ {
			h := b ^ c ^ d
			t := bits.RotateLeft32(a+h+x[r3Idx[i]]+0x6ed9eba1, r3Shift[i%4])
			a, b, c, d = d, t, b, c
		}

		a += aa
		b += bb
		c += cc
		d += dd
	}

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], a)
	binary.LittleEndian.PutUint32(out[4:8], b)
	binary.LittleEndian.PutUint32(out[8:12], c)
	binary.LittleEndian.PutUint32(out[12:16], d)
	return out
}
