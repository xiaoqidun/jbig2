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
	"errors"
)

// DecodeG4 将CCITT Group4数据解码到目标位图
// 入参: stream 位流, image 目标图像
// 返回: error 错误信息
func DecodeG4(stream *BitStream, image *Image) error {
	return decodeG4Context(nil, nil, stream, image, true)
}

// decodeG4Context 在上下文与内存预算约束内将CCITT Group4数据解码到目标位图
// 入参: ctx 上下文, budget 内存预算, stream 位流, image 目标图像, needClear 是否先清空目标位图
// 返回: error 错误信息
func decodeG4Context(ctx context.Context, budget *decodeBudget, stream *BitStream, image *Image, needClear bool) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if stream == nil || image == nil || image.Width() <= 0 || image.Height() <= 0 {
		return errors.New("invalid g4 decode arguments")
	}
	stream.AlignByte()
	if stream.GetPointer() == nil {
		return errors.New("insufficient data for g4 decode")
	}
	dec := NewMMRDecompressor(int(image.Width()), int(image.Height()), stream)
	dec.ctx = ctx
	dec.budget = budget
	return dec.uncompressInto(image, needClear)
}
