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

//go:build amd64 && !purego

#include "textflag.h"

DATA expandShufMask<>+0(SB)/8, $0x0000000000000000
DATA expandShufMask<>+8(SB)/8, $0x0101010101010101
DATA expandShufMask<>+16(SB)/8, $0x0202020202020202
DATA expandShufMask<>+24(SB)/8, $0x0303030303030303
GLOBL expandShufMask<>(SB), (RODATA|NOPTR), $32

DATA expandBitMask<>+0(SB)/8, $0x0102040810204080
DATA expandBitMask<>+8(SB)/8, $0x0102040810204080
DATA expandBitMask<>+16(SB)/8, $0x0102040810204080
DATA expandBitMask<>+24(SB)/8, $0x0102040810204080
GLOBL expandBitMask<>(SB), (RODATA|NOPTR), $32

TEXT ·cpuHasAVX2(SB), NOSPLIT, $0-1
	XORL AX, AX
	CPUID
	CMPL AX, $7
	JL no_avx2
	MOVL $1, AX
	XORL CX, CX
	CPUID
	ANDL $0x18000000, CX
	CMPL CX, $0x18000000
	JNE no_avx2
	XORL CX, CX
	XGETBV
	ANDL $0x06, AX
	CMPL AX, $0x06
	JNE no_avx2
	MOVL $7, AX
	XORL CX, CX
	CPUID
	TESTL $0x20, BX
	JZ no_avx2
	MOVB $1, ret+0(FP)
	RET
no_avx2:
	MOVB $0, ret+0(FP)
	RET

TEXT ·expandPackedToGrayAVX2(SB), NOSPLIT, $0-49
	MOVQ dst+0(FP), DI
	MOVQ dstStride+8(FP), R8
	MOVQ src+16(FP), SI
	MOVQ srcStride+24(FP), R9
	MOVQ fullBytes+32(FP), CX
	MOVQ height+40(FP), DX
	MOVBLZX inverted+48(FP), AX
	ANDQ $-4, CX
	CMPQ CX, $4
	JL expand_ret
	TESTQ DX, DX
	JLE expand_ret
	VMOVDQU expandShufMask<>(SB), Y4
	VMOVDQU expandBitMask<>(SB), Y5
	TESTL AX, AX
	JNZ expand_inverted
	VMOVDQU Y5, Y6
	JMP expand_row_loop
expand_inverted:
	VPXOR Y6, Y6, Y6
expand_row_loop:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $8
	JL expand_tail4
expand_loop8:
	VPBROADCASTD (R10), Y0
	VPBROADCASTD 4(R10), Y1
	VPSHUFB Y4, Y0, Y0
	VPSHUFB Y4, Y1, Y1
	VPAND Y5, Y0, Y0
	VPAND Y5, Y1, Y1
	VPCMPEQB Y6, Y0, Y0
	VPCMPEQB Y6, Y1, Y1
	VMOVDQU Y0, (R11)
	VMOVDQU Y1, 32(R11)
	ADDQ $8, R10
	ADDQ $64, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE expand_loop8
expand_tail4:
	CMPQ BX, $4
	JL expand_next_row
	VPBROADCASTD (R10), Y0
	VPSHUFB Y4, Y0, Y0
	VPAND Y5, Y0, Y0
	VPCMPEQB Y6, Y0, Y0
	VMOVDQU Y0, (R11)
expand_next_row:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ expand_row_loop
	VZEROUPPER
expand_ret:
	RET

TEXT ·invertBytesAVX2(SB), NOSPLIT, $0-16
	MOVQ dst+0(FP), DI
	MOVQ n+8(FP), CX
	TESTQ CX, CX
	JLE inv_ret
	VPCMPEQD Y0, Y0, Y0
	CMPQ CX, $128
	JL inv_loop32_chk
inv_loop128:
	VMOVDQU (DI), Y1
	VMOVDQU 32(DI), Y2
	VMOVDQU 64(DI), Y3
	VMOVDQU 96(DI), Y4
	VPXOR Y0, Y1, Y1
	VPXOR Y0, Y2, Y2
	VPXOR Y0, Y3, Y3
	VPXOR Y0, Y4, Y4
	VMOVDQU Y1, (DI)
	VMOVDQU Y2, 32(DI)
	VMOVDQU Y3, 64(DI)
	VMOVDQU Y4, 96(DI)
	ADDQ $128, DI
	SUBQ $128, CX
	CMPQ CX, $128
	JGE inv_loop128
inv_loop32_chk:
	CMPQ CX, $32
	JL inv_loop8_chk
inv_loop32:
	VMOVDQU (DI), Y1
	VPXOR Y0, Y1, Y1
	VMOVDQU Y1, (DI)
	ADDQ $32, DI
	SUBQ $32, CX
	CMPQ CX, $32
	JGE inv_loop32
inv_loop8_chk:
	CMPQ CX, $8
	JL inv_loop1_chk
inv_loop8:
	NOTQ (DI)
	ADDQ $8, DI
	SUBQ $8, CX
	CMPQ CX, $8
	JGE inv_loop8
inv_loop1_chk:
	TESTQ CX, CX
	JLE inv_done
inv_loop1:
	NOTB (DI)
	INCQ DI
	DECQ CX
	JNZ inv_loop1
inv_done:
	VZEROUPPER
inv_ret:
	RET

TEXT ·composeAlignedAVX2(SB), NOSPLIT, $0-56
	MOVQ dst+0(FP), DI
	MOVQ dstStride+8(FP), R8
	MOVQ src+16(FP), SI
	MOVQ srcStride+24(FP), R9
	MOVQ fullBytes+32(FP), CX
	MOVQ height+40(FP), DX
	MOVQ op+48(FP), AX
	TESTQ CX, CX
	JLE comp_ret
	TESTQ DX, DX
	JLE comp_ret
	CMPQ AX, $0
	JE comp_or_row
	CMPQ AX, $1
	JE comp_and_row
	CMPQ AX, $2
	JE comp_xor_row
	CMPQ AX, $3
	JE comp_xnor_init
	CMPQ AX, $4
	JE comp_rep_row
	RET

comp_or_row:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $128
	JL comp_or_32_chk
comp_or_128:
	VMOVDQU (R11), Y1
	VMOVDQU 32(R11), Y2
	VMOVDQU 64(R11), Y3
	VMOVDQU 96(R11), Y4
	VPOR (R10), Y1, Y1
	VPOR 32(R10), Y2, Y2
	VPOR 64(R10), Y3, Y3
	VPOR 96(R10), Y4, Y4
	VMOVDQU Y1, (R11)
	VMOVDQU Y2, 32(R11)
	VMOVDQU Y3, 64(R11)
	VMOVDQU Y4, 96(R11)
	ADDQ $128, R10
	ADDQ $128, R11
	SUBQ $128, BX
	CMPQ BX, $128
	JGE comp_or_128
comp_or_32_chk:
	CMPQ BX, $32
	JL comp_or_8_chk
comp_or_32:
	VMOVDQU (R11), Y1
	VPOR (R10), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE comp_or_32
comp_or_8_chk:
	CMPQ BX, $8
	JL comp_or_1_chk
comp_or_8:
	MOVQ (R10), AX
	ORQ AX, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE comp_or_8
comp_or_1_chk:
	TESTQ BX, BX
	JLE comp_or_next
comp_or_1:
	MOVB (R10), AL
	ORB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ comp_or_1
comp_or_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ comp_or_row
	VZEROUPPER
	RET

comp_and_row:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $128
	JL comp_and_32_chk
comp_and_128:
	VMOVDQU (R11), Y1
	VMOVDQU 32(R11), Y2
	VMOVDQU 64(R11), Y3
	VMOVDQU 96(R11), Y4
	VPAND (R10), Y1, Y1
	VPAND 32(R10), Y2, Y2
	VPAND 64(R10), Y3, Y3
	VPAND 96(R10), Y4, Y4
	VMOVDQU Y1, (R11)
	VMOVDQU Y2, 32(R11)
	VMOVDQU Y3, 64(R11)
	VMOVDQU Y4, 96(R11)
	ADDQ $128, R10
	ADDQ $128, R11
	SUBQ $128, BX
	CMPQ BX, $128
	JGE comp_and_128
comp_and_32_chk:
	CMPQ BX, $32
	JL comp_and_8_chk
comp_and_32:
	VMOVDQU (R11), Y1
	VPAND (R10), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE comp_and_32
comp_and_8_chk:
	CMPQ BX, $8
	JL comp_and_1_chk
comp_and_8:
	MOVQ (R10), AX
	ANDQ AX, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE comp_and_8
comp_and_1_chk:
	TESTQ BX, BX
	JLE comp_and_next
comp_and_1:
	MOVB (R10), AL
	ANDB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ comp_and_1
comp_and_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ comp_and_row
	VZEROUPPER
	RET

comp_xor_row:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $128
	JL comp_xor_32_chk
comp_xor_128:
	VMOVDQU (R11), Y1
	VMOVDQU 32(R11), Y2
	VMOVDQU 64(R11), Y3
	VMOVDQU 96(R11), Y4
	VPXOR (R10), Y1, Y1
	VPXOR 32(R10), Y2, Y2
	VPXOR 64(R10), Y3, Y3
	VPXOR 96(R10), Y4, Y4
	VMOVDQU Y1, (R11)
	VMOVDQU Y2, 32(R11)
	VMOVDQU Y3, 64(R11)
	VMOVDQU Y4, 96(R11)
	ADDQ $128, R10
	ADDQ $128, R11
	SUBQ $128, BX
	CMPQ BX, $128
	JGE comp_xor_128
comp_xor_32_chk:
	CMPQ BX, $32
	JL comp_xor_8_chk
comp_xor_32:
	VMOVDQU (R11), Y1
	VPXOR (R10), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE comp_xor_32
comp_xor_8_chk:
	CMPQ BX, $8
	JL comp_xor_1_chk
comp_xor_8:
	MOVQ (R10), AX
	XORQ AX, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE comp_xor_8
comp_xor_1_chk:
	TESTQ BX, BX
	JLE comp_xor_next
comp_xor_1:
	MOVB (R10), AL
	XORB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ comp_xor_1
comp_xor_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ comp_xor_row
	VZEROUPPER
	RET

comp_xnor_init:
	VPCMPEQD Y0, Y0, Y0
comp_xnor_row:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $128
	JL comp_xnor_32_chk
comp_xnor_128:
	VMOVDQU (R11), Y1
	VMOVDQU 32(R11), Y2
	VMOVDQU 64(R11), Y3
	VMOVDQU 96(R11), Y4
	VPXOR (R10), Y1, Y1
	VPXOR 32(R10), Y2, Y2
	VPXOR 64(R10), Y3, Y3
	VPXOR 96(R10), Y4, Y4
	VPXOR Y0, Y1, Y1
	VPXOR Y0, Y2, Y2
	VPXOR Y0, Y3, Y3
	VPXOR Y0, Y4, Y4
	VMOVDQU Y1, (R11)
	VMOVDQU Y2, 32(R11)
	VMOVDQU Y3, 64(R11)
	VMOVDQU Y4, 96(R11)
	ADDQ $128, R10
	ADDQ $128, R11
	SUBQ $128, BX
	CMPQ BX, $128
	JGE comp_xnor_128
comp_xnor_32_chk:
	CMPQ BX, $32
	JL comp_xnor_8_chk
comp_xnor_32:
	VMOVDQU (R11), Y1
	VPXOR (R10), Y1, Y1
	VPXOR Y0, Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE comp_xnor_32
comp_xnor_8_chk:
	CMPQ BX, $8
	JL comp_xnor_1_chk
comp_xnor_8:
	MOVQ (R10), AX
	XORQ (R11), AX
	NOTQ AX
	MOVQ AX, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE comp_xnor_8
comp_xnor_1_chk:
	TESTQ BX, BX
	JLE comp_xnor_next
comp_xnor_1:
	MOVB (R10), AL
	XORB (R11), AL
	NOTB AL
	MOVB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ comp_xnor_1
comp_xnor_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ comp_xnor_row
	VZEROUPPER
	RET

comp_rep_row:
	MOVQ SI, R10
	MOVQ DI, R11
	MOVQ CX, BX
	CMPQ BX, $128
	JL comp_rep_32_chk
comp_rep_128:
	VMOVDQU (R10), Y1
	VMOVDQU 32(R10), Y2
	VMOVDQU 64(R10), Y3
	VMOVDQU 96(R10), Y4
	VMOVDQU Y1, (R11)
	VMOVDQU Y2, 32(R11)
	VMOVDQU Y3, 64(R11)
	VMOVDQU Y4, 96(R11)
	ADDQ $128, R10
	ADDQ $128, R11
	SUBQ $128, BX
	CMPQ BX, $128
	JGE comp_rep_128
comp_rep_32_chk:
	CMPQ BX, $32
	JL comp_rep_8_chk
comp_rep_32:
	VMOVDQU (R10), Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE comp_rep_32
comp_rep_8_chk:
	CMPQ BX, $8
	JL comp_rep_1_chk
comp_rep_8:
	MOVQ (R10), AX
	MOVQ AX, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
	CMPQ BX, $8
	JGE comp_rep_8
comp_rep_1_chk:
	TESTQ BX, BX
	JLE comp_rep_next
comp_rep_1:
	MOVB (R10), AL
	MOVB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ comp_rep_1
comp_rep_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ comp_rep_row
	VZEROUPPER
comp_ret:
	RET
