// Copyright 2026-2027 肖其顿 (XIAO QI DUN)
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package jbig2

import (
	"context"
	"encoding/binary"
	"errors"
)

// bitPlaneExpandTable 将1字节的8个高位优先像素位展开至uint64的8个字节最低位
var bitPlaneExpandTable = func() (table [256]uint64) {
	for value := range table {
		var expanded uint64
		for bit := uint(0); bit < 8; bit++ {
			if value&(1<<(7-bit)) != 0 {
				expanded |= 1 << (bit * 8)
			}
		}
		table[value] = expanded
	}
	return
}()

// HTRDProc 半色调区域的解码参数与状态
type HTRDProc struct {
	HBW, HBH    uint32
	HMMR        bool
	HTEMPLATE   uint8
	HNUMPATS    uint32
	HPATS       []*Image
	HDEFPIXEL   bool
	HCOMBOP     ComposeOp
	HENABLESKIP bool
	HGW, HGH    uint32
	HGX, HGY    int32
	HRX, HRY    uint16
	HPW, HPH    uint8
	ctx         context.Context
	budget      *decodeBudget
}

// NewHTRDProc 创建半色调区域解码器
// 返回: *HTRDProc 半色调区域解码器
func NewHTRDProc() *HTRDProc {
	return &HTRDProc{}
}

// imageIsAllZero 判断图像有效像素区域是否全部为白色零值
// 入参: img 图像
// 返回: bool 是否全白
func imageIsAllZero(img *Image) bool {
	if img == nil || img.width <= 0 || img.height <= 0 {
		return true
	}
	fullBytes := int(img.width >> 3)
	tailBits := uint(img.width & 7)
	tailMask := byte(0xff << (8 - tailBits))
	stride := int(img.stride)
	data := img.data
	for y := 0; y < int(img.height); y++ {
		row := data[y*stride:]
		idx := 0
		for ; idx+8 <= fullBytes; idx += 8 {
			if binary.LittleEndian.Uint64(row[idx:]) != 0 {
				return false
			}
		}
		for ; idx < fullBytes; idx++ {
			if row[idx] != 0 {
				return false
			}
		}
		if tailBits != 0 && row[fullBytes]&tailMask != 0 {
			return false
		}
	}
	return true
}

// applyWordOp 将64位源像素字按组合操作写入目标大端字节切片
// 入参: dst 目标8字节切片, word 64位源像素字, op 组合操作
func applyWordOp(dst []byte, word uint64, op ComposeOp) {
	switch op {
	case ComposeOr:
		if word != 0 {
			binary.BigEndian.PutUint64(dst, binary.BigEndian.Uint64(dst)|word)
		}
	case ComposeAnd:
		binary.BigEndian.PutUint64(dst, binary.BigEndian.Uint64(dst)&word)
	case ComposeXor:
		if word != 0 {
			binary.BigEndian.PutUint64(dst, binary.BigEndian.Uint64(dst)^word)
		}
	case ComposeXnor:
		binary.BigEndian.PutUint64(dst, ^(binary.BigEndian.Uint64(dst) ^ word))
	case ComposeReplace:
		binary.BigEndian.PutUint64(dst, word)
	}
}

// applyByteOp 将单字节源像素按组合操作写入目标字节指针
// 入参: dst 目标字节指针, val 源字节, op 组合操作
func applyByteOp(dst *byte, val byte, op ComposeOp) {
	switch op {
	case ComposeOr:
		*dst |= val
	case ComposeAnd:
		*dst &= val
	case ComposeXor:
		*dst ^= val
	case ComposeXnor:
		*dst = ^(*dst ^ val)
	case ComposeReplace:
		*dst = val
	}
}

// composeOrthoPatternRow 使用64位寄存器按行拼接正交规整网格中的连续模式像素并批量写入目标行
// 入参: dstRow 目标行字节切片, dstX 起始横坐标, pw 模式宽度, patRow 当前模式行查找表, indices 本行模式索引序列, op 组合操作
func composeOrthoPatternRow(dstRow []byte, dstX, pw int, patRow []uint16, indices []uint32, op ComposeOp) {
	n := len(indices)
	if n == 0 {
		return
	}
	dstByte := dstX >> 3
	dstBit := uint(dstX & 7)
	j := 0
	var buf uint64
	var nbits uint
	if dstBit == 0 {
		switch pw {
		case 4:
			for ; j+16 <= n; j += 16 {
				s := indices[j : j+16]
				word := uint64(patRow[s[0]])<<60 | uint64(patRow[s[1]])<<56 | uint64(patRow[s[2]])<<52 | uint64(patRow[s[3]])<<48 |
					uint64(patRow[s[4]])<<44 | uint64(patRow[s[5]])<<40 | uint64(patRow[s[6]])<<36 | uint64(patRow[s[7]])<<32 |
					uint64(patRow[s[8]])<<28 | uint64(patRow[s[9]])<<24 | uint64(patRow[s[10]])<<20 | uint64(patRow[s[11]])<<16 |
					uint64(patRow[s[12]])<<12 | uint64(patRow[s[13]])<<8 | uint64(patRow[s[14]])<<4 | uint64(patRow[s[15]])
				applyWordOp(dstRow[dstByte:], word, op)
				dstByte += 8
			}
		case 8:
			for ; j+8 <= n; j += 8 {
				s := indices[j : j+8]
				word := uint64(patRow[s[0]])<<56 | uint64(patRow[s[1]])<<48 | uint64(patRow[s[2]])<<40 | uint64(patRow[s[3]])<<32 |
					uint64(patRow[s[4]])<<24 | uint64(patRow[s[5]])<<16 | uint64(patRow[s[6]])<<8 | uint64(patRow[s[7]])
				applyWordOp(dstRow[dstByte:], word, op)
				dstByte += 8
			}
		case 16:
			for ; j+4 <= n; j += 4 {
				s := indices[j : j+4]
				word := uint64(patRow[s[0]])<<48 | uint64(patRow[s[1]])<<32 | uint64(patRow[s[2]])<<16 | uint64(patRow[s[3]])
				applyWordOp(dstRow[dstByte:], word, op)
				dstByte += 8
			}
		}
	} else {
		needHead := 8 - dstBit
		for j < n && nbits < needHead {
			buf = (buf << uint(pw)) | uint64(patRow[indices[j]])
			nbits += uint(pw)
			j++
		}
		if nbits < needHead {
			mask := byte(0xff<<(8-nbits)) >> dstBit
			val := byte(buf<<(8-nbits)) >> dstBit
			dstRow[dstByte] = composeByte(dstRow[dstByte], val, mask, op)
			return
		}
		remHead := nbits - needHead
		headMask := byte((1 << needHead) - 1)
		headVal := byte(buf >> remHead)
		dstRow[dstByte] = composeByte(dstRow[dstByte], headVal, headMask, op)
		dstByte++
		nbits = remHead
		if remHead == 0 {
			buf = 0
		} else {
			buf &= (uint64(1) << remHead) - 1
		}
	}
	pwu := uint(pw)
	for ; j < n; j++ {
		v := uint64(patRow[indices[j]])
		if nbits+pwu < 64 {
			buf = (buf << pwu) | v
			nbits += pwu
			continue
		}
		rem := nbits + pwu - 64
		word := (buf << (pwu - rem)) | (v >> rem)
		applyWordOp(dstRow[dstByte:], word, op)
		dstByte += 8
		if rem == 0 {
			buf = 0
		} else {
			buf = v & ((uint64(1) << rem) - 1)
		}
		nbits = rem
	}
	for nbits >= 8 {
		nbits -= 8
		applyByteOp(&dstRow[dstByte], byte(buf>>nbits), op)
		dstByte++
	}
	if nbits > 0 {
		tailMask := byte(0xff << (8 - nbits))
		tailVal := byte(buf << (8 - nbits))
		dstRow[dstByte] = composeByte(dstRow[dstByte], tailVal, tailMask, op)
	}
}

// DecodeArith 使用算术编码解码半色调区域
// 入参: arithDecoder 算术解码器, gbContexts 上下文
// 返回: *Image 图像, error 错误信息
func (h *HTRDProc) DecodeArith(arithDecoder *ArithDecoder, gbContexts []ArithCtx) (*Image, error) {
	return h.decodeArithInto(arithDecoder, gbContexts, nil)
}

// decodeArithInto 使用算术编码将半色调区域解码到指定图像
// 入参: arithDecoder 算术解码器, gbContexts 上下文, dst 目标图像，为nil时新建
// 返回: *Image 图像, error 错误信息
func (h *HTRDProc) decodeArithInto(arithDecoder *ArithDecoder, gbContexts []ArithCtx, dst *Image) (*Image, error) {
	if err := checkContext(h.ctx); err != nil {
		return nil, err
	}
	if h.HGW > JBig2MaxImageSize || h.HGH > JBig2MaxImageSize || h.HBW > JBig2MaxImageSize || h.HBH > JBig2MaxImageSize {
		return nil, errors.New("image size too large")
	}
	if arithDecoder == nil {
		return nil, errors.New("arith decoder is nil")
	}
	defer arithDecoder.syncStream()
	var hSkip *Image
	if h.HENABLESKIP {
		skipBytes, err := h.budget.imageBytes(int32(h.HGW), int32(h.HGH), false)
		if err != nil {
			return nil, err
		}
		if err := h.budget.reserveMemory(skipBytes); err != nil {
			return nil, err
		}
		defer h.budget.releaseMemory(skipBytes)
		hSkip = acquirePooledImage(int32(h.HGW), int32(h.HGH))
		if hSkip == nil {
			return nil, errors.New("failed to create skip image")
		}
		defer releasePooledImage(hSkip)
		hbw, hbh := int64(h.HBW), int64(h.HBH)
		hpw, hph := int64(h.HPW), int64(h.HPH)
		hrx, hry := int64(h.HRX), int64(h.HRY)
		for mg := uint32(0); mg < h.HGH; mg++ {
			if mg&63 == 0 {
				if err := checkContext(h.ctx); err != nil {
					return nil, err
				}
			}
			skipRow := hSkip.row(int32(mg))
			xPosition := int64(h.HGX) + int64(mg)*hry
			yPosition := int64(h.HGY) + int64(mg)*hrx
			for ng := uint32(0); ng < h.HGW; ng++ {
				x := xPosition >> 8
				y := yPosition >> 8
				if (x+hpw <= 0) || (x >= hbw) || (y+hph <= 0) || (y >= hbh) {
					setPixelInRow(skipRow, int32(ng))
				}
				xPosition += hrx
				yPosition -= hry
			}
		}
	}
	hbpp := max(ceilLog2(h.HNUMPATS), 1)
	grd := NewGRDProc()
	grd.MMR = h.HMMR
	grd.GBW = h.HGW
	grd.GBH = h.HGH
	grd.GBTEMPLATE = h.HTEMPLATE
	grd.TPGDON = false
	grd.USESKIP = h.HENABLESKIP
	grd.SKIP = hSkip
	grd.ctx = h.ctx
	grd.budget = h.budget
	if h.HTEMPLATE <= 1 {
		grd.GBAT[0] = 3
	} else {
		grd.GBAT[0] = 2
	}
	grd.GBAT[1] = -1
	if grd.GBTEMPLATE == 0 {
		grd.GBAT[2] = -3
		grd.GBAT[3] = -1
		grd.GBAT[4] = 2
		grd.GBAT[5] = -2
		grd.GBAT[6] = -2
		grd.GBAT[7] = -2
	}
	gsbpp := int(hbpp)
	planeBytes, err := h.budget.imageBytes(int32(h.HGW), int32(h.HGH), false)
	if err != nil {
		return nil, err
	}
	if h.budget != nil {
		totalPlanesBytes, err := checkProduct("memory", planeBytes, uint64(gsbpp), h.budget.limits.MaxMemoryBytes)
		if err != nil {
			return nil, err
		}
		if err := h.budget.checkAddMemory(totalPlanesBytes); err != nil {
			return nil, err
		}
	}
	gsplanes := make([]*Image, gsbpp)
	var planesMem uint64
	defer func() {
		for _, p := range gsplanes {
			releasePooledImage(p)
		}
		h.budget.releaseMemory(planesMem)
	}()
	for i := gsbpp - 1; i >= 0; i-- {
		if err := checkContext(h.ctx); err != nil {
			return nil, err
		}
		if h.HGW > JBig2MaxImageSize || h.HGH > JBig2MaxImageSize {
			return nil, errors.New("arith decoding failure")
		}
		if err := h.budget.reserveMemory(planeBytes); err != nil {
			return nil, err
		}
		planesMem += planeBytes
		pImage := acquirePooledImage(int32(h.HGW), int32(h.HGH))
		if pImage == nil {
			return nil, errors.New("failed to decode plane")
		}
		gsplanes[i] = pImage
		if _, err := grd.decodeArithClean(arithDecoder, gbContexts, pImage); err != nil {
			if grd.err != nil {
				return nil, grd.err
			}
			return nil, errors.New("arith decoding failure")
		}
		if i < gsbpp-1 {
			gsplanes[i].ComposeFrom(0, 0, gsplanes[i+1], ComposeXor)
		}
	}
	return h.decodeImageInto(gsplanes, dst)
}

// DecodeMMR 使用MMR解码半色调区域
// 入参: stream 位流
// 返回: *Image 半色调区域图像, error 错误信息
func (h *HTRDProc) DecodeMMR(stream *BitStream) (*Image, error) {
	return h.decodeMMRInto(stream, nil)
}

// decodeMMRInto 使用MMR将半色调区域解码到指定图像
// 入参: stream 位流, dst 目标图像，为nil时新建
// 返回: *Image 半色调区域图像, error 错误信息
func (h *HTRDProc) decodeMMRInto(stream *BitStream, dst *Image) (*Image, error) {
	if err := checkContext(h.ctx); err != nil {
		return nil, err
	}
	if h.HGW > JBig2MaxImageSize || h.HGH > JBig2MaxImageSize || h.HBW > JBig2MaxImageSize || h.HBH > JBig2MaxImageSize {
		return nil, errors.New("image size too large")
	}
	hbpp := max(ceilLog2(h.HNUMPATS), 1)
	gsbpp := int(hbpp)
	planeBytes, err := h.budget.imageBytes(int32(h.HGW), int32(h.HGH), false)
	if err != nil {
		return nil, err
	}
	if h.budget != nil {
		totalPlanesBytes, err := checkProduct("memory", planeBytes, uint64(gsbpp), h.budget.limits.MaxMemoryBytes)
		if err != nil {
			return nil, err
		}
		if err := h.budget.checkAddMemory(totalPlanesBytes); err != nil {
			return nil, err
		}
	}
	gsplanes := make([]*Image, gsbpp)
	var planesMem uint64
	defer func() {
		for _, p := range gsplanes {
			releasePooledImage(p)
		}
		h.budget.releaseMemory(planesMem)
	}()
	for j := gsbpp - 1; j >= 0; j-- {
		if err := checkContext(h.ctx); err != nil {
			return nil, err
		}
		if err := h.budget.reserveMemory(planeBytes); err != nil {
			return nil, err
		}
		planesMem += planeBytes
		pImg := acquirePooledImage(int32(h.HGW), int32(h.HGH))
		if pImg == nil {
			return nil, errors.New("failed to create image")
		}
		gsplanes[j] = pImg
		decoder := NewMMRDecompressor(int(h.HGW), int(h.HGH), stream)
		decoder.ctx = h.ctx
		decoder.budget = h.budget
		if err := decoder.uncompressInto(pImg, false); err != nil {
			return nil, err
		}
		if j < gsbpp-1 {
			gsplanes[j].ComposeFrom(0, 0, gsplanes[j+1], ComposeXor)
		}
	}
	return h.decodeImageInto(gsplanes, dst)
}

// decodeOrthoGridInto 使用64位寄存器按行拼接批写正交规整半色调网格
// 入参: gsplanes 模式索引位平面, htReg 目标图像, patCount 有效模式数量
// 返回: *Image 图像, error 错误信息
func (h *HTRDProc) decodeOrthoGridInto(gsplanes []*Image, htReg *Image, patCount uint32) (*Image, error) {
	pw := int64(h.HPW)
	ph := int64(h.HPH)
	hbw, hbh := int64(h.HBW), int64(h.HBH)
	x0 := int64(h.HGX) >> 8
	y0 := int64(h.HGY) >> 8
	maxPat := patCount - 1
	pats := h.HPATS
	op := h.HCOMBOP
	planes := len(gsplanes)
	dstStride := int(htReg.stride)
	totalEntries := int(patCount) * int(ph)
	var patRowsBuf [2048]uint16
	var patRows []uint16
	if totalEntries <= len(patRowsBuf) {
		patRows = patRowsBuf[:totalEntries]
	} else {
		patRows = make([]uint16, totalEntries)
	}
	for p := uint32(0); p < patCount; p++ {
		pat := pats[p]
		if pat == nil {
			continue
		}
		pStride := int(pat.stride)
		pData := pat.data
		if pw <= 8 {
			shift := uint(8 - pw)
			for py := 0; py < int(ph); py++ {
				patRows[py*int(patCount)+int(p)] = uint16(pData[py*pStride] >> shift)
			}
		} else {
			shift := uint(16 - pw)
			for py := 0; py < int(ph); py++ {
				off := py * pStride
				patRows[py*int(patCount)+int(p)] = (uint16(pData[off])<<8 | uint16(pData[off+1])) >> shift
			}
		}
	}
	var ngStart int64
	if x0 < 0 {
		ngStart = (-x0) / pw
	}
	var ngEnd int64
	if x0 < hbw {
		ngEnd = (hbw-1-x0)/pw + 1
		if ngEnd > int64(h.HGW) {
			ngEnd = int64(h.HGW)
		}
	}
	if ngStart >= ngEnd {
		return htReg, nil
	}
	visibleCount := int(ngEnd - ngStart)
	var indicesBuf [512]uint32
	var rowIndices []uint32
	if visibleCount <= len(indicesBuf) {
		rowIndices = indicesBuf[:visibleCount]
	} else {
		rowIndices = make([]uint32, visibleCount)
	}
	var planeRowsBuf [16][]byte
	var planeRows [][]byte
	if planes <= len(planeRowsBuf) {
		planeRows = planeRowsBuf[:planes]
	} else {
		planeRows = make([][]byte, planes)
	}
	for mg := uint32(0); mg < h.HGH; mg++ {
		if mg&63 == 0 {
			if err := checkContext(h.ctx); err != nil {
				return nil, err
			}
		}
		y := y0 + int64(mg)*pw
		pyStart := max(int64(0), -y)
		pyEnd := min(ph, hbh-y)
		if pyStart >= pyEnd {
			continue
		}
		for i := 0; i < planes; i++ {
			planeRows[i] = gsplanes[i].row(int32(mg))
		}
		pos := 0
		ng := uint32(ngStart)
		endNg := uint32(ngEnd)
		for ng < endNg && ng&7 != 0 {
			var patIndex uint32
			byteIdx := ng >> 3
			bitShift := uint(7 - (ng & 7))
			for i := 0; i < planes; i++ {
				patIndex |= uint32((planeRows[i][byteIdx]>>bitShift)&1) << uint(i)
			}
			if patIndex > maxPat {
				patIndex = maxPat
			}
			rowIndices[pos] = patIndex
			pos++
			ng++
		}
		if planes <= 8 {
			for ; ng+8 <= endNg; ng += 8 {
				byteIdx := ng >> 3
				var packed uint64
				for i := 0; i < planes; i++ {
					packed |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i)
				}
				dst := rowIndices[pos : pos+8]
				for k := 0; k < 8; k++ {
					idx := uint32(packed & 0xff)
					if idx > maxPat {
						idx = maxPat
					}
					dst[k] = idx
					packed >>= 8
				}
				pos += 8
			}
		} else if planes <= 16 {
			for ; ng+8 <= endNg; ng += 8 {
				byteIdx := ng >> 3
				var lo, hi uint64
				for i := 0; i < 8; i++ {
					lo |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i)
				}
				for i := 8; i < planes; i++ {
					hi |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i-8)
				}
				dst := rowIndices[pos : pos+8]
				for k := 0; k < 8; k++ {
					idx := uint32(lo&0xff) | uint32(hi&0xff)<<8
					if idx > maxPat {
						idx = maxPat
					}
					dst[k] = idx
					lo >>= 8
					hi >>= 8
				}
				pos += 8
			}
		}
		for ; ng < endNg; ng++ {
			var patIndex uint32
			byteIdx := ng >> 3
			bitShift := uint(7 - (ng & 7))
			for i := 0; i < planes; i++ {
				patIndex |= uint32((planeRows[i][byteIdx]>>bitShift)&1) << uint(i)
			}
			if patIndex > maxPat {
				patIndex = maxPat
			}
			rowIndices[pos] = patIndex
			pos++
		}
		innerStart := ngStart
		innerEnd := ngEnd
		if x0+innerStart*pw < 0 {
			if pat := pats[rowIndices[0]]; pat != nil {
				pat.ComposeTo(htReg, int32(x0+innerStart*pw), int32(y), op)
			}
			innerStart++
		}
		if innerEnd > innerStart && x0+innerEnd*pw > hbw {
			lastIdx := rowIndices[innerEnd-1-ngStart]
			if pat := pats[lastIdx]; pat != nil {
				pat.ComposeTo(htReg, int32(x0+(innerEnd-1)*pw), int32(y), op)
			}
			innerEnd--
		}
		if innerStart < innerEnd {
			inner := rowIndices[innerStart-ngStart : innerEnd-ngStart]
			dstX := int(x0 + innerStart*pw)
			for py := pyStart; py < pyEnd; py++ {
				composeOrthoPatternRow(htReg.data[int(y+py)*dstStride:], dstX, int(pw), patRows[int(py)*int(patCount):], inner, op)
			}
		}
	}
	return htReg, nil
}

// decodeImageInto 根据索引位平面在半色调网格上将字典模式合成到目标图像
// 入参: gsplanes 从低位到高位排列的模式索引位平面, htReg 目标图像，为nil时新建
// 返回: *Image 图像, error 错误信息
func (h *HTRDProc) decodeImageInto(gsplanes []*Image, htReg *Image) (*Image, error) {
	if err := checkContext(h.ctx); err != nil {
		return nil, err
	}
	if htReg == nil {
		if _, err := h.budget.checkImage(int32(h.HBW), int32(h.HBH), false); err != nil {
			return nil, err
		}
		htReg = NewImage(int32(h.HBW), int32(h.HBH))
		if htReg == nil {
			return nil, errors.New("failed to create target image")
		}
		if h.HDEFPIXEL {
			htReg.Fill(true)
		}
	}
	patCount := min(h.HNUMPATS, uint32(len(h.HPATS)))
	if patCount == 0 || h.HGW == 0 || h.HGH == 0 {
		return htReg, nil
	}
	op := h.HCOMBOP
	skipZero := op == ComposeOr || op == ComposeXor
	maxPW, maxPH := int64(h.HPW), int64(h.HPH)
	uniformPats := op >= ComposeOr && op <= ComposeReplace && h.HRY == 0 && h.HPW > 0 && h.HPH > 0 && h.HPW <= 16 &&
		int64(h.HRX) == int64(h.HPW)<<8 && uint64(patCount)*uint64(h.HPH) <= 65536
	var allZeroBuf [4]uint64
	var allZero []uint64
	if skipZero {
		words := int((patCount + 63) >> 6)
		if words <= len(allZeroBuf) {
			allZero = allZeroBuf[:words]
		} else {
			allZero = make([]uint64, words)
		}
	}
	for i := uint32(0); i < patCount; i++ {
		pat := h.HPATS[i]
		if pat != nil {
			if int64(pat.width) > maxPW {
				maxPW = int64(pat.width)
			}
			if int64(pat.height) > maxPH {
				maxPH = int64(pat.height)
			}
			if uniformPats && (pat.width != int32(h.HPW) || pat.height != int32(h.HPH)) {
				uniformPats = false
			}
			if skipZero && imageIsAllZero(pat) {
				allZero[i>>6] |= 1 << uint(i&63)
			}
		} else {
			if skipZero {
				allZero[i>>6] |= 1 << uint(i&63)
			} else {
				uniformPats = false
			}
		}
	}
	if maxPW <= 0 || maxPH <= 0 {
		return htReg, nil
	}
	planes := len(gsplanes)
	needBytes := int((h.HGW + 7) >> 3)
	if uniformPats && planes > 0 {
		allPlanesOK := true
		for i := 0; i < planes; i++ {
			p := gsplanes[i]
			if p == nil || p.width < int32(h.HGW) || p.height < int32(h.HGH) || int(p.stride) < needBytes {
				allPlanesOK = false
				break
			}
		}
		if allPlanesOK {
			return h.decodeOrthoGridInto(gsplanes, htReg, patCount)
		}
	}
	hbw, hbh := int64(h.HBW), int64(h.HBH)
	hgx, hgy := int64(h.HGX), int64(h.HGY)
	hrx, hry := int64(h.HRX), int64(h.HRY)
	maxPat := patCount - 1
	pats := h.HPATS
	planeRows := make([][]byte, planes)
	lastNg := int64(h.HGW - 1)
	for mg := uint32(0); mg < h.HGH; mg++ {
		if mg&63 == 0 {
			if err := checkContext(h.ctx); err != nil {
				return nil, err
			}
		}
		xPosition := hgx + int64(mg)*hry
		yPosition := hgy + int64(mg)*hrx
		xRowEnd := (xPosition + lastNg*hrx) >> 8
		yRowEnd := (yPosition - lastNg*hry) >> 8
		if xRowEnd+maxPW <= 0 || (xPosition>>8) >= hbw || (yPosition>>8)+maxPH <= 0 || yRowEnd >= hbh {
			continue
		}
		allValid := true
		for i := 0; i < planes; i++ {
			if gsplanes[i] != nil {
				row := gsplanes[i].row(int32(mg))
				planeRows[i] = row
				if len(row) < needBytes || gsplanes[i].width < int32(h.HGW) {
					allValid = false
				}
			} else {
				planeRows[i] = nil
				allValid = false
			}
		}
		for ng := uint32(0); ng < h.HGW; ng += 8 {
			count := min(uint32(8), h.HGW-ng)
			xLast := (xPosition + int64(count-1)*hrx) >> 8
			yLast := (yPosition - int64(count-1)*hry) >> 8
			if xLast+maxPW <= 0 || (xPosition>>8) >= hbw || (yPosition>>8)+maxPH <= 0 || yLast >= hbh {
				xPosition += int64(count) * hrx
				yPosition -= int64(count) * hry
				continue
			}
			byteIdx := ng >> 3
			if allValid && planes <= 8 {
				var packed uint64
				for i := 0; i < planes; i++ {
					packed |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i)
				}
				for k := uint32(0); k < count; k++ {
					x := xPosition >> 8
					y := yPosition >> 8
					if x+maxPW > 0 && x < hbw && y+maxPH > 0 && y < hbh {
						patIndex := uint32(packed & 0xff)
						if patIndex > maxPat {
							patIndex = maxPat
						}
						if !skipZero || allZero[patIndex>>6]&(1<<uint(patIndex&63)) == 0 {
							if pat := pats[patIndex]; pat != nil {
								pat.ComposeTo(htReg, int32(x), int32(y), op)
							}
						}
					}
					packed >>= 8
					xPosition += hrx
					yPosition -= hry
				}
				continue
			}
			if allValid && planes <= 16 {
				var lo, hi uint64
				for i := 0; i < 8; i++ {
					lo |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i)
				}
				for i := 8; i < planes; i++ {
					hi |= bitPlaneExpandTable[planeRows[i][byteIdx]] << uint(i-8)
				}
				for k := uint32(0); k < count; k++ {
					x := xPosition >> 8
					y := yPosition >> 8
					if x+maxPW > 0 && x < hbw && y+maxPH > 0 && y < hbh {
						patIndex := uint32(lo&0xff) | uint32(hi&0xff)<<8
						if patIndex > maxPat {
							patIndex = maxPat
						}
						if !skipZero || allZero[patIndex>>6]&(1<<uint(patIndex&63)) == 0 {
							if pat := pats[patIndex]; pat != nil {
								pat.ComposeTo(htReg, int32(x), int32(y), op)
							}
						}
					}
					lo >>= 8
					hi >>= 8
					xPosition += hrx
					yPosition -= hry
				}
				continue
			}
			for k := uint32(0); k < count; k++ {
				x := xPosition >> 8
				y := yPosition >> 8
				if x+maxPW > 0 && x < hbw && y+maxPH > 0 && y < hbh {
					var patIndex uint32
					col := int32(ng + k)
					for i := 0; i < planes; i++ {
						if gsplanes[i] != nil {
							patIndex |= getPixelFromRow(planeRows[i], col, gsplanes[i].width) << uint(i)
						}
					}
					if patIndex > maxPat {
						patIndex = maxPat
					}
					if !skipZero || allZero[patIndex>>6]&(1<<uint(patIndex&63)) == 0 {
						if pat := pats[patIndex]; pat != nil {
							pat.ComposeTo(htReg, int32(x), int32(y), op)
						}
					}
				}
				xPosition += hrx
				yPosition -= hry
			}
		}
	}
	return htReg, nil
}
