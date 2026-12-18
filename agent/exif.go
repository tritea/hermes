// JPEG EXIF 方向标签解析（票 54，spec 决策 61）：只判“带不带方向”——带
// 方向的 JPEG 预览直接退回原图（标准库解码不应用方向，缩了会转错；精确旋
// 转不做，票 54 评论 5 的从宽口径）。纯函数、不分配大内存，畸形数据一律返
// 回 0（无方向）。
package main

import (
	"bytes"
	"encoding/binary"
)

// exifOrientationTag 是 IFD0 里的方向标签；type 3 = SHORT。
const exifOrientationTag = 0x0112

// jpegEXIFOrientation 解 JPEG 的 EXIF orientation（1..8）；无 EXIF、非 JPEG、
// 畸形结构一律返回 0。按段遍历（≤ exifMaxSegments 段防畸形循环），APP1 载荷
// 以 "Exif\0\0" 开头才下探 TIFF。
func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 0 // 非 JPEG
	}
	pos := 2
	for seg := 0; seg < exifMaxSegments && pos+4 <= len(data); seg++ {
		if data[pos] != 0xFF {
			return 0
		}
		marker := data[pos+1]
		switch marker {
		case 0xD8, 0x01: // SOI/TEM：无长度字段
			pos += 2
			continue
		case 0xD9: // EOI
			return 0
		}
		segLen := int(data[pos+2])<<8 | int(data[pos+3])
		if segLen < 2 || pos+2+segLen > len(data) {
			return 0 // 畸形长度
		}
		payload := data[pos+4 : pos+2+segLen]
		if marker == 0xE1 && bytes.HasPrefix(payload, exifHeader) {
			return tiffOrientation(payload[len(exifHeader):])
		}
		if marker == 0xDA { // SOS：之后是熵编码数据，不再有段
			return 0
		}
		pos += 2 + segLen
	}
	return 0
}

const (
	exifMaxSegments = 64
)

// exifHeader 是 APP1 载荷的 TIFF 前缀。
var exifHeader = []byte("Exif\x00\x00")

// tiffOrientation 解 TIFF 头与 IFD0，返回方向标签的 SHORT 值；畸形返回 0。
// 载荷从 TIFF 头开始（II/MM、魔数 42、IFD0 偏移）。
func tiffOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder = binary.LittleEndian
	switch {
	case bytes.HasPrefix(tiff, []byte("II")):
		order = binary.LittleEndian
	case bytes.HasPrefix(tiff, []byte("MM")):
		order = binary.BigEndian
	default:
		return 0
	}
	magic := order.Uint16(tiff[2:4])
	if magic != 42 {
		return 0
	}
	ifdOff := int(order.Uint32(tiff[4:8]))
	if ifdOff < 0 || ifdOff+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifdOff : ifdOff+2]))
	// 条目数防炸：IFD 常见几个条目，超过 512 视为畸形。
	if count <= 0 || count > 512 {
		return 0
	}
	entry := ifdOff + 2
	for i := 0; i < count; i++ {
		at := entry + i*12
		if at+12 > len(tiff) {
			return 0
		}
		tag := order.Uint16(tiff[at : at+2])
		if tag != exifOrientationTag {
			continue
		}
		typ := order.Uint16(tiff[at+2 : at+4])
		if typ != 3 { // SHORT
			return 0
		}
		// 值内联在条目的后 4 字节（SHORT 占前 2 字节，按字节序解）。
		return int(order.Uint16(tiff[at+8 : at+10]))
	}
	return 0
}
