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

// SymbolDict 符号字典
type SymbolDict struct {
	implicitReferences bool
	inheritedCount     int
	gbContexts         []ArithCtx
	grContexts         []ArithCtx
	slabGroups         []*symbolSlabGroup
	Images             []*Image
}

// NewSymbolDict 创建符号字典
// 返回: *SymbolDict 符号字典
func NewSymbolDict() *SymbolDict {
	return &SymbolDict{}
}

// DeepCopy 复制符号图像及算术上下文，副本不共享像素或上下文数据
// 返回: *SymbolDict 符号字典副本
func (s *SymbolDict) DeepCopy() *SymbolDict {
	dst := NewSymbolDict()
	dst.implicitReferences = s.implicitReferences
	for _, img := range s.Images {
		if img != nil {
			dst.Images = append(dst.Images, img.Duplicate())
		} else {
			dst.Images = append(dst.Images, nil)
		}
	}
	dst.gbContexts = make([]ArithCtx, len(s.gbContexts))
	copy(dst.gbContexts, s.gbContexts)
	dst.grContexts = make([]ArithCtx, len(s.grContexts))
	copy(dst.grContexts, s.grContexts)
	return dst
}

// AddImage 添加图像到字典
// 保存图像引用，不复制像素数据
// 入参: image 图像
func (s *SymbolDict) AddImage(image *Image) {
	s.Images = append(s.Images, image)
}

// NumImages 获取字典中的图像数量
// 返回: int 图像数量
func (s *SymbolDict) NumImages() int {
	return len(s.Images)
}

// GetImage 从字典获取图像
// 返回内部图像而非副本，索引无效时返回nil
// 入参: index 索引
// 返回: *Image 图像
func (s *SymbolDict) GetImage(index int) *Image {
	if index < 0 || index >= len(s.Images) {
		return nil
	}
	return s.Images[index]
}

// GbContexts 获取通用区域的算术上下文
// 返回内部切片而非副本，修改切片会改变字典上下文
// 返回: []ArithCtx 上下文切片
func (s *SymbolDict) GbContexts() []ArithCtx {
	return s.gbContexts
}

// GrContexts 获取细化区域的算术上下文
// 返回内部切片而非副本，修改切片会改变字典上下文
// 返回: []ArithCtx 上下文切片
func (s *SymbolDict) GrContexts() []ArithCtx {
	return s.grContexts
}

// SetGbContexts 设置通用区域的算术上下文
// 保存切片引用，不复制上下文
// 入参: contexts 上下文切片
func (s *SymbolDict) SetGbContexts(contexts []ArithCtx) {
	s.gbContexts = contexts
}

// SetGrContexts 设置细化区域的算术上下文
// 保存切片引用，不复制上下文
// 入参: contexts 上下文切片
func (s *SymbolDict) SetGrContexts(contexts []ArithCtx) {
	s.grContexts = contexts
}

// attachSlabGroup 为符号字典挂接其自有的池化64KiB像素块组
// 入参: g 像素块组
func (s *SymbolDict) attachSlabGroup(g *symbolSlabGroup) {
	if s == nil || g == nil {
		return
	}
	s.slabGroups = append(s.slabGroups, g)
}

// inheritSlabGroups 递增并关联输入符号字典持有的池化像素块组，确保继承符号不被提前回池
// 入参: src 输入符号字典
func (s *SymbolDict) inheritSlabGroups(src *SymbolDict) {
	if s == nil || src == nil || len(src.slabGroups) == 0 {
		return
	}
	for _, g := range src.slabGroups {
		if g == nil {
			continue
		}
		exists := false
		for _, own := range s.slabGroups {
			if own == g {
				exists = true
				break
			}
		}
		if !exists {
			g.retain()
			s.slabGroups = append(s.slabGroups, g)
		}
	}
}

// releaseSlabs 释放符号字典关联的全部池化像素块组引用
func (s *SymbolDict) releaseSlabs() {
	if s == nil || len(s.slabGroups) == 0 {
		return
	}
	for _, g := range s.slabGroups {
		g.release()
	}
	s.slabGroups = nil
}
