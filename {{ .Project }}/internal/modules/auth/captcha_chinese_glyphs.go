package auth

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"sync"
	"unicode/utf8"
)

const pointCaptchaChineseMagic = "CG1B"

var (
	pointCaptchaChineseGlyphOnce    sync.Once
	pointCaptchaChineseGlyphBlocks  [][]byte
	pointCaptchaChineseGlyphCount   int
	pointCaptchaChineseGlyphIndexes map[rune]int
	pointCaptchaChineseGlyphErr     error
)

func loadChinesePointCaptchaGlyphs() error {
	pointCaptchaChineseGlyphOnce.Do(func() {
		blocks, indexes, count, err := parseChinesePointCaptchaGlyphs(pointCaptchaChineseBitmapData, pointCaptchaChineseGlyphSet)
		if err != nil {
			pointCaptchaChineseGlyphErr = err
			return
		}
		pointCaptchaChineseGlyphBlocks = blocks
		pointCaptchaChineseGlyphCount = count
		pointCaptchaChineseGlyphIndexes = indexes
	})
	return pointCaptchaChineseGlyphErr
}

func parseChinesePointCaptchaGlyphs(encoded, glyphSet string) ([][]byte, map[rune]int, int, error) {
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("decode Chinese captcha glyph data: %w", err)
	}
	if len(payload) < 16 || string(payload[:4]) != pointCaptchaChineseMagic {
		return nil, nil, 0, errors.New("Chinese captcha glyph header is invalid")
	}
	glyphCount := int(binary.BigEndian.Uint32(payload[4:8]))
	chunkSize := int(binary.BigEndian.Uint32(payload[8:12]))
	blockCount := int(binary.BigEndian.Uint32(payload[12:16]))
	expectedCount := utf8.RuneCountInString(glyphSet)
	expectedBlocks := (expectedCount + pointCaptchaChineseChunkGlyphs - 1) / pointCaptchaChineseChunkGlyphs
	if glyphCount != expectedCount || chunkSize != pointCaptchaChineseChunkGlyphs || blockCount != expectedBlocks {
		return nil, nil, 0, errors.New("Chinese captcha glyph metadata is invalid")
	}
	headerBytes := 16 + blockCount*4
	if len(payload) < headerBytes {
		return nil, nil, 0, errors.New("Chinese captcha glyph table is truncated")
	}
	blocks := make([][]byte, blockCount)
	offset := headerBytes
	for index := range blockCount {
		size := int(binary.BigEndian.Uint32(payload[16+index*4 : 20+index*4]))
		if size <= 0 || offset+size > len(payload) {
			return nil, nil, 0, errors.New("Chinese captcha glyph block length is invalid")
		}
		blocks[index] = payload[offset : offset+size]
		offset += size
	}
	if offset != len(payload) {
		return nil, nil, 0, errors.New("Chinese captcha glyph payload has trailing bytes")
	}
	indexes := make(map[rune]int, expectedCount)
	for index, character := range []rune(glyphSet) {
		indexes[character] = index
	}
	return blocks, indexes, glyphCount, nil
}

func decodeChinesePointCaptchaBlock(block []byte, expectedGlyphs int) ([]byte, error) {
	reader, err := zlib.NewReader(bytes.NewReader(block))
	if err != nil {
		return nil, fmt.Errorf("open Chinese captcha glyph block: %w", err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("decompress Chinese captcha glyph block: %w", err)
	}
	if len(data) != expectedGlyphs*pointCaptchaChineseBitmapBytes {
		return nil, errors.New("Chinese captcha glyph block length is invalid")
	}
	return data, nil
}

func hasChinesePointCaptchaGlyph(character rune) bool {
	if loadChinesePointCaptchaGlyphs() != nil {
		return false
	}
	_, ok := pointCaptchaChineseGlyphIndexes[character]
	return ok
}

func newChinesePointCaptchaGlyph(character rune, size int) (*image.Alpha, error) {
	if err := loadChinesePointCaptchaGlyphs(); err != nil {
		return nil, err
	}
	index, ok := pointCaptchaChineseGlyphIndexes[character]
	if !ok {
		return nil, fmt.Errorf("point captcha glyph %q is unavailable", character)
	}
	if size <= 0 {
		return nil, errors.New("point captcha glyph size must be positive")
	}
	blockIndex := index / pointCaptchaChineseChunkGlyphs
	blockStart := blockIndex * pointCaptchaChineseChunkGlyphs
	expectedGlyphs := min(pointCaptchaChineseChunkGlyphs, pointCaptchaChineseGlyphCount-blockStart)
	blockData, err := decodeChinesePointCaptchaBlock(pointCaptchaChineseGlyphBlocks[blockIndex], expectedGlyphs)
	if err != nil {
		return nil, err
	}
	localIndex := index - blockStart
	source := blockData[localIndex*pointCaptchaChineseBitmapBytes : (localIndex+1)*pointCaptchaChineseBitmapBytes]
	glyph := image.NewAlpha(image.Rect(0, 0, size, size))
	// Area resampling turns the 64x64 1-bit masks into smooth antialiased
	// grayscale coverage when shrinking to the captcha's display size.
	ratio := float64(pointCaptchaChineseBitmapSize) / float64(size)
	scale := 255.0 / (ratio * ratio)
	for y := 0; y < size; y++ {
		top, bottom := float64(y)*ratio, float64(y+1)*ratio
		for x := 0; x < size; x++ {
			left, right := float64(x)*ratio, float64(x+1)*ratio
			coverage := 0.0
			for sourceY := int(top); sourceY < min(int(math.Ceil(bottom)), pointCaptchaChineseBitmapSize); sourceY++ {
				weightY := min(bottom, float64(sourceY+1)) - max(top, float64(sourceY))
				rowOffset := sourceY * pointCaptchaChineseBitmapSize
				for sourceX := int(left); sourceX < min(int(math.Ceil(right)), pointCaptchaChineseBitmapSize); sourceX++ {
					bitIndex := rowOffset + sourceX
					if (source[bitIndex>>3] & (1 << (7 - (bitIndex & 7)))) == 0 {
						continue
					}
					weightX := min(right, float64(sourceX+1)) - max(left, float64(sourceX))
					coverage += weightX * weightY
				}
			}
			glyph.Pix[y*glyph.Stride+x] = uint8(math.Round(coverage * scale))
		}
	}
	return glyph, nil
}
