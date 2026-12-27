// Copyright 2026 肖其顿 (XIAO QI DUN)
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
	maxPW, maxPH := int64(h.HPW), int64(h.HPH)
	for i := uint32(0); i < patCount; i++ {
		if pat := h.HPATS[i]; pat != nil {
			if int64(pat.width) > maxPW {
				maxPW = int64(pat.width)
			}
			if int64(pat.height) > maxPH {
				maxPH = int64(pat.height)
			}
		}
	}
	if maxPW <= 0 || maxPH <= 0 {
		return htReg, nil
	}
	hbw, hbh := int64(h.HBW), int64(h.HBH)
	hgx, hgy := int64(h.HGX), int64(h.HGY)
	hrx, hry := int64(h.HRX), int64(h.HRY)
	maxPat := patCount - 1
	pats := h.HPATS
	op := h.HCOMBOP
	planes := len(gsplanes)
	planeRows := make([][]byte, planes)
	needBytes := int((h.HGW + 7) >> 3)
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
						if pat := pats[patIndex]; pat != nil {
							pat.ComposeTo(htReg, int32(x), int32(y), op)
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
						if pat := pats[patIndex]; pat != nil {
							pat.ComposeTo(htReg, int32(x), int32(y), op)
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
					if pat := pats[patIndex]; pat != nil {
						pat.ComposeTo(htReg, int32(x), int32(y), op)
					}
				}
				xPosition += hrx
				yPosition -= hry
			}
		}
	}
	return htReg, nil
}
