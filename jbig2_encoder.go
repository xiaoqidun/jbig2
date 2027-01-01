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
	"fmt"
	"image"
	"io"
	"runtime"
	"sync"
)

var (
	// ErrInvalidImage 图像为空或尺寸及存储无效
	ErrInvalidImage = errors.New("invalid image")
	// ErrNonBinaryImage 图像包含非黑白或非完全不透明像素
	ErrNonBinaryImage = errors.New("image is not binary")
	// ErrLimitExceeded 编解码超过尺寸或资源限制
	ErrLimitExceeded = errors.New("limit exceeded")
	// ErrClosed 编码器已关闭
	ErrClosed = errors.New("encoder is closed")
	// ErrNoPages 未提供可编码的页面
	ErrNoPages = errors.New("no pages to encode")
)

// Options 单页无损编码参数
// 零值使用默认设置，ResolutionX和ResolutionY的单位为像素每米，0表示未知
// MaxPixels限制每页像素数，0表示64Mi像素，尺寸另受JBig2MaxImageSize限制
// MaxPageBytes限制每页编码数据及段头的总字节数，0表示128MiB，不包含文件头及文件结束段
type Options struct {
	ResolutionX  uint32
	ResolutionY  uint32
	MaxPixels    uint64
	MaxPageBytes uint64
}

// Encoder JBIG2编码器
// 通过NewEncoder创建，逐页写入同一文档，使用后不可复制或并发调用
type Encoder struct {
	w             io.Writer
	pageIndex     uint32
	segmentNumber uint64
	expectedPages uint32
	started       bool
	closed        bool
	err           error
}

// encodePageJob 并发页编码任务
type encodePageJob struct {
	pageNumber uint32
	src        image.Image
	done       chan encodePageResult
}

// encodePageResult 并发页编码结果
type encodePageResult struct {
	page *encodedPage
	err  error
}

// NewEncoder 创建编码器
// 创建时不写入数据，不关闭w，调用Close完成文件
// 入参: w 写入器
// 返回: *Encoder 编码器
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{w: w}
}

// Encode 编码JBIG2单页文件
// 写入完整文件，不关闭w，src及opts的约定与Encoder.Encode相同
// 入参: w 写入器, src 图像, opts 编码参数
// 返回: error 错误信息
func Encode(w io.Writer, src image.Image, opts *Options) error {
	return EncodeContext(context.Background(), w, src, opts)
}

// EncodeContext 编码完整单页文件并响应取消，不关闭w
// 失败时调用方应丢弃输出，页准备和写入约定与Encoder.EncodeContext相同
// 入参: ctx 取消上下文, w 写入器, src 图像, opts 编码参数
// 返回: error 错误信息
func EncodeContext(ctx context.Context, w io.Writer, src image.Image, opts *Options) error {
	enc := NewEncoder(w)
	enc.expectedPages = 1
	if err := enc.EncodeContext(ctx, src, opts); err != nil {
		return err
	}
	return enc.close(ctx)
}

// EncodeAll 编码JBIG2多页文件
// 按images顺序写入完整文件，各页可具有不同尺寸，opts应用于全部页面，不关闭w
// 空切片返回ErrNoPages，失败时可能已写出部分文件，调用方应丢弃失败输出
// 入参: w 写入器, images 图像列表, opts 编码参数
// 返回: error 错误信息
func EncodeAll(w io.Writer, images []image.Image, opts *Options) error {
	return EncodeAllContext(context.Background(), w, images, opts)
}

// EncodeAllContext 编码完整多页文件并响应取消，不关闭w
// 失败时可能已写出部分文件，调用方应丢弃失败输出
// 入参: ctx 取消上下文, w 写入器, images 图像列表, opts 编码参数
// 返回: error 错误信息
func EncodeAllContext(ctx context.Context, w io.Writer, images []image.Image, opts *Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(images) == 0 {
		return ErrNoPages
	}
	if uint64(len(images))*3+1 > uint64(^uint32(0))+1 {
		return ErrLimitExceeded
	}
	enc := NewEncoder(w)
	enc.expectedPages = uint32(len(images))
	if err := enc.EncodeAllContext(ctx, images, opts); err != nil {
		return err
	}
	return enc.close(ctx)
}

// EncodeEmbedded 编码JBIG2单页嵌入数据
// 写入不含文件头、页结束段和文件结束段的页面数据，不生成全局段，不关闭w
// 页面关联为1，可用于PDF的JBIG2Decode，也可由NewDecoderWithGlobals以nil全局段解码
// 入参: w 写入器, src 图像, opts 编码参数
// 返回: error 错误信息
func EncodeEmbedded(w io.Writer, src image.Image, opts *Options) error {
	return EncodeEmbeddedContext(context.Background(), w, src, opts)
}

// EncodeEmbeddedContext 编码单页嵌入数据并响应取消，不关闭w
// 数据组织与EncodeEmbedded相同，失败时调用方应丢弃输出
// 入参: ctx 取消上下文, w 写入器, src 图像, opts 编码参数
// 返回: error 错误信息
func EncodeEmbeddedContext(ctx context.Context, w io.Writer, src image.Image, opts *Options) error {
	enc := NewEncoder(w)
	if err := enc.checkState(); err != nil {
		return err
	}
	page, err := prepareEncodedPage(ctx, src, opts, 1, false, true)
	if err != nil {
		return err
	}
	defer page.release()
	return enc.writePage(ctx, page, 1, false)
}

// Encode 编码下一页
// src必须是完全不透明的黑白图像，opts为nil时使用默认设置
// 不修改或保留src，输入错误不提交本页，写入错误后编码器不可继续使用
// 入参: src 图像, opts 编码参数
// 返回: error 错误信息
func (e *Encoder) Encode(src image.Image, opts *Options) error {
	return e.EncodeContext(context.Background(), src, opts)
}

// EncodeContext 编码下一页并响应取消，不保留ctx
// 页准备失败或取消时不提交本页，可重试；写入阶段失败或取消后不可继续使用
// 入参: ctx 取消上下文, src 图像, opts 编码参数
// 返回: error 错误信息
func (e *Encoder) EncodeContext(ctx context.Context, src image.Image, opts *Options) error {
	if err := e.checkState(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.pageIndex == ^uint32(0) || e.segmentNumber+3 > uint64(^uint32(0)) {
		return ErrLimitExceeded
	}
	pageNumber := e.pageIndex + 1
	page, err := prepareEncodedPage(ctx, src, opts, pageNumber, true, true)
	if err != nil {
		return fmt.Errorf("page %d: %w", pageNumber, err)
	}
	defer page.release()
	segCount := uint64(len(page.stripes)) + 2
	if e.segmentNumber+segCount > uint64(^uint32(0)) {
		return ErrLimitExceeded
	}
	if !e.started {
		if err := e.writeFileHeader(ctx); err != nil {
			return err
		}
		e.started = true
	}
	if err := e.writePage(ctx, page, pageNumber, true); err != nil {
		return err
	}
	e.pageIndex = pageNumber
	e.segmentNumber += segCount
	return nil
}

// EncodeAll 编码并追加全部给定页面
// opts应用于本次全部页面，空切片不写入数据，成功后仍可追加页面，调用Close完成文件
// 失败时保留已经写入的页面，输入错误可从未提交的页面继续，写入错误不可恢复
// 入参: images 图像列表, opts 编码参数
// 返回: error 错误信息
func (e *Encoder) EncodeAll(images []image.Image, opts *Options) error {
	return e.EncodeAllContext(context.Background(), images, opts)
}

// EncodeAllContext 按顺序追加全部页面并响应取消
// 失败时保留已写入页面，未提交页面的重试约定与EncodeContext相同
// 入参: ctx 取消上下文, images 图像列表, opts 编码参数
// 返回: error 错误信息
func (e *Encoder) EncodeAllContext(ctx context.Context, images []image.Image, opts *Options) error {
	if err := e.checkState(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	workers := min(len(images), runtime.GOMAXPROCS(0))
	if workers <= 1 {
		for _, img := range images {
			if err := e.EncodeContext(ctx, img, opts); err != nil {
				return err
			}
		}
		return nil
	}
	maxByPage := uint64(^uint32(0)) - uint64(e.pageIndex)
	var maxBySeg uint64
	if e.segmentNumber <= uint64(^uint32(0)) {
		maxBySeg = (uint64(^uint32(0)) - e.segmentNumber) / 3
	}
	limitCount := min(maxByPage, maxBySeg)
	if limitCount == 0 {
		return ErrLimitExceeded
	}
	validCount := len(images)
	if uint64(validCount) > limitCount {
		validCount = int(limitCount)
	}
	workers = min(workers, validCount)
	if workers <= 1 {
		for _, img := range images {
			if err := e.EncodeContext(ctx, img, opts); err != nil {
				return err
			}
		}
		return nil
	}
	optVal := normalizeEncodeOptions(opts)
	workCtx, cancel := context.WithCancel(ctx)
	jobs := make(chan encodePageJob, workers)
	slots := make([]chan encodePageResult, workers)
	for i := range slots {
		slots[i] = make(chan encodePageResult, 1)
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for job := range jobs {
				page, err := prepareEncodedPage(workCtx, job.src, &optVal, job.pageNumber, true, false)
				job.done <- encodePageResult{page: page, err: err}
			}
		}()
	}
	basePage := e.pageIndex
	nextSubmit := 0
	for ; nextSubmit < workers; nextSubmit++ {
		jobs <- encodePageJob{
			pageNumber: basePage + uint32(nextSubmit) + 1,
			src:        images[nextSubmit],
			done:       slots[nextSubmit],
		}
	}
	var retErr error
	for nextWrite := 0; nextWrite < validCount; nextWrite++ {
		slot := slots[nextWrite%workers]
		res := <-slot
		pageNumber := basePage + uint32(nextWrite) + 1
		if res.err != nil {
			retErr = fmt.Errorf("page %d: %w", pageNumber, res.err)
			break
		}
		if err := ctx.Err(); err != nil {
			res.page.release()
			retErr = err
			break
		}
		if nextSubmit < validCount {
			jobs <- encodePageJob{
				pageNumber: basePage + uint32(nextSubmit) + 1,
				src:        images[nextSubmit],
				done:       slot,
			}
			nextSubmit++
		}
		segCount := uint64(len(res.page.stripes)) + 2
		if e.segmentNumber+segCount > uint64(^uint32(0)) {
			res.page.release()
			retErr = ErrLimitExceeded
			break
		}
		if !e.started {
			if err := e.writeFileHeader(ctx); err != nil {
				res.page.release()
				retErr = err
				break
			}
			e.started = true
		}
		if err := e.writePage(ctx, res.page, pageNumber, true); err != nil {
			res.page.release()
			retErr = err
			break
		}
		res.page.release()
		e.pageIndex = pageNumber
		e.segmentNumber += segCount
	}
	cancel()
	close(jobs)
	wg.Wait()
	for i := range slots {
		select {
		case rem := <-slots[i]:
			rem.page.release()
		default:
		}
	}
	if retErr != nil {
		return retErr
	}
	if validCount < len(images) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ErrLimitExceeded
	}
	return nil
}

// Close 完成编码并写入文件结束段
// 不关闭或刷新调用方的w，成功后重复调用返回nil，写入失败后重复调用返回首次错误
// 未编码任何页面时返回ErrNoPages并关闭编码器，不写入空文件
// 返回: error 错误信息
func (e *Encoder) Close() error {
	return e.close(context.Background())
}

// close 写入文件结束段并响应本次操作的取消
// 入参: ctx 取消上下文
// 返回: error 错误信息
func (e *Encoder) close(ctx context.Context) error {
	if e.err != nil {
		return e.err
	}
	if e.closed {
		return nil
	}
	e.closed = true
	if !e.started {
		e.err = ErrNoPages
		return e.err
	}
	return e.writeSegmentHeader(ctx, 51, 0, 0, e.segmentNumber)
}

// checkState 检查编码器是否可继续写入
// 返回: error 错误信息
func (e *Encoder) checkState() error {
	if e.err != nil {
		return e.err
	}
	if e.closed {
		return ErrClosed
	}
	if e.w == nil {
		return errors.New("encoder has no writer")
	}
	return nil
}

// write 写入完整数据并保留首次写入错误
// 入参: ctx 取消上下文, data 数据
// 返回: error 错误信息
func (e *Encoder) write(ctx context.Context, data []byte) error {
	if e.err != nil {
		return e.err
	}
	err := ctx.Err()
	if err != nil {
		e.err = fmt.Errorf("write: %w", err)
		return e.err
	}
	n, err := e.w.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		e.err = fmt.Errorf("write: %w", err)
	}
	return e.err
}

// writeFileHeader 写入顺序组织文件头
// 入参: ctx 取消上下文
// 返回: error 错误信息
func (e *Encoder) writeFileHeader(ctx context.Context) error {
	var header [13]byte
	copy(header[:8], jbig2Signature)
	header[8] = 3
	if e.expectedPages == 0 {
		return e.write(ctx, header[:9])
	}
	header[8] = 1
	binary.BigEndian.PutUint32(header[9:], e.expectedPages)
	return e.write(ctx, header[:])
}

// writeSegmentHeader 写入无引用段头
// 入参: ctx 取消上下文, kind 段类型, page 页号, length 数据长度, number 段编号
// 返回: error 错误信息
func (e *Encoder) writeSegmentHeader(ctx context.Context, kind byte, page, length uint32, number uint64) error {
	var header [14]byte
	binary.BigEndian.PutUint32(header[:4], uint32(number))
	header[4] = kind
	if page <= 255 {
		header[6] = byte(page)
		binary.BigEndian.PutUint32(header[7:11], length)
		return e.write(ctx, header[:11])
	}
	header[4] |= 0x40
	binary.BigEndian.PutUint32(header[6:10], page)
	binary.BigEndian.PutUint32(header[10:14], length)
	return e.write(ctx, header[:])
}

// writePage 写入已编码的页面段
// 入参: ctx 取消上下文, page 页面数据, number 页号, endPage 是否写入页结束段
// 返回: error 错误信息
func (e *Encoder) writePage(ctx context.Context, page *encodedPage, number uint32, endPage bool) error {
	var info [19]byte
	binary.BigEndian.PutUint32(info[:4], uint32(page.width))
	binary.BigEndian.PutUint32(info[4:8], uint32(page.height))
	binary.BigEndian.PutUint32(info[8:12], page.resolutionX)
	binary.BigEndian.PutUint32(info[12:16], page.resolutionY)
	info[16] = 1
	segNum := e.segmentNumber
	if err := e.writeSegmentHeader(ctx, 48, number, uint32(len(info)), segNum); err != nil {
		return err
	}
	if err := e.write(ctx, info[:]); err != nil {
		return err
	}
	segNum++
	var region [26]byte
	binary.BigEndian.PutUint32(region[:4], uint32(page.width))
	region[17] = 0x08
	copy(region[18:], []byte{3, 0xff, 0xfd, 0xff, 2, 0xfe, 0xfe, 0xfe})
	for _, st := range page.stripes {
		binary.BigEndian.PutUint32(region[4:8], uint32(st.height))
		binary.BigEndian.PutUint32(region[12:16], uint32(st.y))
		if err := e.writeSegmentHeader(ctx, 39, number, uint32(len(region)+len(st.data)), segNum); err != nil {
			return err
		}
		if err := e.write(ctx, region[:]); err != nil {
			return err
		}
		if err := e.write(ctx, st.data); err != nil {
			return err
		}
		segNum++
	}
	if endPage {
		return e.writeSegmentHeader(ctx, 49, number, 0, segNum)
	}
	return nil
}
