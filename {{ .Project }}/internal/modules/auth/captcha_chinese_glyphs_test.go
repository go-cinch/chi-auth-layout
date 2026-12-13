package auth

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestChinesePointCaptchaGlyphsRetainGrayEdges(t *testing.T) {
	t.Parallel()
	for _, size := range []int{24, 32, 40} {
		for _, character := range "永国验证码警赢" {
			glyph, err := newChinesePointCaptchaGlyph(character, size)
			if err != nil {
				t.Fatal(err)
			}
			if glyph.Bounds().Dx() != size || glyph.Bounds().Dy() != size {
				t.Fatalf("%q: unexpected dimensions %v", character, glyph.Bounds())
			}
			transparent, solid, edge := false, false, false
			for _, alpha := range glyph.Pix {
				transparent = transparent || alpha == 0
				solid = solid || alpha >= 240
				edge = edge || (alpha > 0 && alpha < 240)
			}
			if !transparent || !solid || !edge {
				t.Fatalf("%q at size %d: missing background, stroke or antialiased edge", character, size)
			}
		}
	}
}

func TestChinesePointCaptchaGlyphsBoundaryChunks(t *testing.T) {
	t.Parallel()
	runes := []rune(pointCaptchaChineseGlyphSet)
	for _, index := range []int{0, pointCaptchaChineseChunkGlyphs - 1, pointCaptchaChineseChunkGlyphs, len(runes) - 1} {
		glyph, err := newChinesePointCaptchaGlyph(runes[index], 32)
		if err != nil {
			t.Fatalf("index %d (%q): %v", index, runes[index], err)
		}
		nonempty := false
		for _, alpha := range glyph.Pix {
			if alpha > 0 {
				nonempty = true
				break
			}
		}
		if !nonempty {
			t.Fatalf("index %d (%q): empty glyph", index, runes[index])
		}
	}
}

func TestChinesePointCaptchaGlyphsValidateInput(t *testing.T) {
	t.Parallel()
	if _, err := newChinesePointCaptchaGlyph('🙂', 32); err == nil {
		t.Fatal("unsupported glyph accepted")
	}
	if _, err := newChinesePointCaptchaGlyph('中', 0); err == nil {
		t.Fatal("zero size accepted")
	}
}

func TestChinesePointCaptchaGlyphParsingErrors(t *testing.T) {
	t.Parallel()
	if _, _, _, err := parseChinesePointCaptchaGlyphs("!!!invalid!!!", "中"); err == nil {
		t.Fatal("invalid base64 accepted")
	}
	if _, _, _, err := parseChinesePointCaptchaGlyphs(base64.StdEncoding.EncodeToString([]byte("BAD!")), "中"); err == nil {
		t.Fatal("invalid header accepted")
	}
	badMeta := make([]byte, 16)
	copy(badMeta[:4], pointCaptchaChineseMagic)
	binary.BigEndian.PutUint32(badMeta[4:8], 2)
	binary.BigEndian.PutUint32(badMeta[8:12], pointCaptchaChineseChunkGlyphs)
	binary.BigEndian.PutUint32(badMeta[12:16], 1)
	if _, _, _, err := parseChinesePointCaptchaGlyphs(base64.StdEncoding.EncodeToString(badMeta), "中"); err == nil {
		t.Fatal("mismatched glyph count accepted")
	}
	truncatedTable := make([]byte, 16)
	copy(truncatedTable[:4], pointCaptchaChineseMagic)
	binary.BigEndian.PutUint32(truncatedTable[4:8], 1)
	binary.BigEndian.PutUint32(truncatedTable[8:12], pointCaptchaChineseChunkGlyphs)
	binary.BigEndian.PutUint32(truncatedTable[12:16], 1)
	if _, _, _, err := parseChinesePointCaptchaGlyphs(base64.StdEncoding.EncodeToString(truncatedTable), "中"); err == nil {
		t.Fatal("truncated block table accepted")
	}
	badBlockLen := make([]byte, 20)
	copy(badBlockLen, truncatedTable)
	binary.BigEndian.PutUint32(badBlockLen[16:20], 99)
	if _, _, _, err := parseChinesePointCaptchaGlyphs(base64.StdEncoding.EncodeToString(badBlockLen), "中"); err == nil {
		t.Fatal("out-of-bounds block length accepted")
	}
	trailing := append(make([]byte, 20), 1, 2)
	copy(trailing, truncatedTable)
	binary.BigEndian.PutUint32(trailing[16:20], 1)
	if _, _, _, err := parseChinesePointCaptchaGlyphs(base64.StdEncoding.EncodeToString(trailing), "中"); err == nil {
		t.Fatal("trailing payload bytes accepted")
	}
	if _, err := decodeChinesePointCaptchaBlock([]byte("not-zlib"), 1); err == nil {
		t.Fatal("invalid zlib accepted")
	}
	var shortBuf bytes.Buffer
	writer := zlib.NewWriter(&shortBuf)
	_, _ = writer.Write([]byte{1, 2, 3})
	_ = writer.Close()
	if _, err := decodeChinesePointCaptchaBlock(shortBuf.Bytes(), 1); err == nil {
		t.Fatal("short decompressed block accepted")
	}
}
