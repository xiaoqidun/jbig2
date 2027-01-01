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

TEXT ·composeWideAVX2(SB), NOSPLIT, $0-72
	MOVQ dst+0(FP), DI
	MOVQ dstStride+8(FP), R8
	MOVQ src+16(FP), SI
	MOVQ srcStride+24(FP), R9
	MOVQ midBytes+32(FP), R12
	MOVQ height+40(FP), DX
	MOVQ shift+48(FP), CX
	MOVQ tailBits+56(FP), BX
	TESTQ DX, DX
	JLE wide_ret
	TESTQ R12, R12
	JL wide_ret
	MOVQ $8, AX
	SUBQ CX, AX
	VMOVQ AX, X12
	VMOVQ CX, X13
	MOVL $0xFF, AX
	SHRL CL, AX
	MOVQ AX, R15
	VMOVD AX, X15
	VPBROADCASTB X15, Y15
	NOTB AL
	MOVBLZX AL, AX
	VMOVD AX, X14
	VPBROADCASTB X14, Y14
	XORQ R13, R13
	TESTQ BX, BX
	JLE wide_dispatch
	MOVQ CX, R10
	MOVQ $8, CX
	SUBQ BX, CX
	MOVL $0xFF, AX
	SHLB CL, AL
	MOVBLZX AL, R13
	MOVQ R10, CX
	CMPQ BX, CX
	JLE wide_dispatch
	ORQ $0x100, R13
wide_dispatch:
	MOVQ op+64(FP), AX
	CMPQ AX, $0
	JE wide_or_row
	CMPQ AX, $1
	JE wide_and_init
	CMPQ AX, $2
	JE wide_xor_row
	CMPQ AX, $3
	JE wide_xnor_init
	CMPQ AX, $4
	JE wide_rep_init
	VZEROUPPER
	RET

wide_or_row:
	MOVBLZX (SI), AX
	SHRB CL, AL
	ORB AL, (DI)
	LEAQ 1(SI), R10
	LEAQ 1(DI), R11
	MOVQ R12, BX
	CMPQ BX, $64
	JL wide_or_32_chk
wide_or_64:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VMOVDQU 31(R10), Y3
	VMOVDQU 32(R10), Y4
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPSLLW X12, Y3, Y3
	VPSRLW X13, Y4, Y4
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPAND Y14, Y3, Y3
	VPAND Y15, Y4, Y4
	VPOR Y2, Y1, Y1
	VPOR Y4, Y3, Y3
	VPOR (R11), Y1, Y1
	VPOR 32(R11), Y3, Y3
	VMOVDQU Y1, (R11)
	VMOVDQU Y3, 32(R11)
	ADDQ $64, R10
	ADDQ $64, R11
	SUBQ $64, BX
	CMPQ BX, $64
	JGE wide_or_64
wide_or_32_chk:
	CMPQ BX, $32
	JL wide_or_16_chk
wide_or_32:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPOR Y2, Y1, Y1
	VPOR (R11), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE wide_or_32
wide_or_16_chk:
	CMPQ BX, $16
	JL wide_or_8_chk
wide_or_16:
	VMOVDQU -1(R10), X1
	VMOVDQU (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VPOR (R11), X1, X1
	VMOVDQU X1, (R11)
	ADDQ $16, R10
	ADDQ $16, R11
	SUBQ $16, BX
wide_or_8_chk:
	CMPQ BX, $8
	JL wide_or_1_chk
wide_or_8:
	VMOVQ -1(R10), X1
	VMOVQ (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVQ (R11), X2
	VPOR X2, X1, X1
	VMOVQ X1, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
wide_or_1_chk:
	TESTQ BX, BX
	JLE wide_or_tail
wide_or_1:
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	ORB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ wide_or_1
wide_or_tail:
	TESTQ R13, R13
	JZ wide_or_next
	TESTQ $0x100, R13
	JZ wide_or_tail_prev
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	JMP wide_or_tail_apply
wide_or_tail_prev:
	MOVBLZX -1(R10), AX
	SHLW $8, AX
	SHRW CL, AX
wide_or_tail_apply:
	MOVQ R13, BX
	ANDB BL, AL
	ORB AL, (R11)
wide_or_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ wide_or_row
	VZEROUPPER
	RET

wide_and_init:
	XORQ $0xFF, R15
wide_and_row:
	MOVBLZX (SI), AX
	SHRB CL, AL
	MOVQ R15, BX
	ORB BL, AL
	ANDB AL, (DI)
	LEAQ 1(SI), R10
	LEAQ 1(DI), R11
	MOVQ R12, BX
	CMPQ BX, $64
	JL wide_and_32_chk
wide_and_64:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VMOVDQU 31(R10), Y3
	VMOVDQU 32(R10), Y4
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPSLLW X12, Y3, Y3
	VPSRLW X13, Y4, Y4
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPAND Y14, Y3, Y3
	VPAND Y15, Y4, Y4
	VPOR Y2, Y1, Y1
	VPOR Y4, Y3, Y3
	VPAND (R11), Y1, Y1
	VPAND 32(R11), Y3, Y3
	VMOVDQU Y1, (R11)
	VMOVDQU Y3, 32(R11)
	ADDQ $64, R10
	ADDQ $64, R11
	SUBQ $64, BX
	CMPQ BX, $64
	JGE wide_and_64
wide_and_32_chk:
	CMPQ BX, $32
	JL wide_and_16_chk
wide_and_32:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPOR Y2, Y1, Y1
	VPAND (R11), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE wide_and_32
wide_and_16_chk:
	CMPQ BX, $16
	JL wide_and_8_chk
wide_and_16:
	VMOVDQU -1(R10), X1
	VMOVDQU (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VPAND (R11), X1, X1
	VMOVDQU X1, (R11)
	ADDQ $16, R10
	ADDQ $16, R11
	SUBQ $16, BX
wide_and_8_chk:
	CMPQ BX, $8
	JL wide_and_1_chk
wide_and_8:
	VMOVQ -1(R10), X1
	VMOVQ (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVQ (R11), X2
	VPAND X2, X1, X1
	VMOVQ X1, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
wide_and_1_chk:
	TESTQ BX, BX
	JLE wide_and_tail
wide_and_1:
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	ANDB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ wide_and_1
wide_and_tail:
	TESTQ R13, R13
	JZ wide_and_next
	TESTQ $0x100, R13
	JZ wide_and_tail_prev
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	JMP wide_and_tail_apply
wide_and_tail_prev:
	MOVBLZX -1(R10), AX
	SHLW $8, AX
	SHRW CL, AX
wide_and_tail_apply:
	MOVQ R13, BX
	ANDB BL, AL
	NOTB BL
	ORB BL, AL
	ANDB AL, (R11)
wide_and_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ wide_and_row
	VZEROUPPER
	RET

wide_xor_row:
	MOVBLZX (SI), AX
	SHRB CL, AL
	XORB AL, (DI)
	LEAQ 1(SI), R10
	LEAQ 1(DI), R11
	MOVQ R12, BX
	CMPQ BX, $64
	JL wide_xor_32_chk
wide_xor_64:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VMOVDQU 31(R10), Y3
	VMOVDQU 32(R10), Y4
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPSLLW X12, Y3, Y3
	VPSRLW X13, Y4, Y4
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPAND Y14, Y3, Y3
	VPAND Y15, Y4, Y4
	VPOR Y2, Y1, Y1
	VPOR Y4, Y3, Y3
	VPXOR (R11), Y1, Y1
	VPXOR 32(R11), Y3, Y3
	VMOVDQU Y1, (R11)
	VMOVDQU Y3, 32(R11)
	ADDQ $64, R10
	ADDQ $64, R11
	SUBQ $64, BX
	CMPQ BX, $64
	JGE wide_xor_64
wide_xor_32_chk:
	CMPQ BX, $32
	JL wide_xor_16_chk
wide_xor_32:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPOR Y2, Y1, Y1
	VPXOR (R11), Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE wide_xor_32
wide_xor_16_chk:
	CMPQ BX, $16
	JL wide_xor_8_chk
wide_xor_16:
	VMOVDQU -1(R10), X1
	VMOVDQU (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VPXOR (R11), X1, X1
	VMOVDQU X1, (R11)
	ADDQ $16, R10
	ADDQ $16, R11
	SUBQ $16, BX
wide_xor_8_chk:
	CMPQ BX, $8
	JL wide_xor_1_chk
wide_xor_8:
	VMOVQ -1(R10), X1
	VMOVQ (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVQ (R11), X2
	VPXOR X2, X1, X1
	VMOVQ X1, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
wide_xor_1_chk:
	TESTQ BX, BX
	JLE wide_xor_tail
wide_xor_1:
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	XORB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ wide_xor_1
wide_xor_tail:
	TESTQ R13, R13
	JZ wide_xor_next
	TESTQ $0x100, R13
	JZ wide_xor_tail_prev
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	JMP wide_xor_tail_apply
wide_xor_tail_prev:
	MOVBLZX -1(R10), AX
	SHLW $8, AX
	SHRW CL, AX
wide_xor_tail_apply:
	MOVQ R13, BX
	ANDB BL, AL
	XORB AL, (R11)
wide_xor_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ wide_xor_row
	VZEROUPPER
	RET

wide_xnor_init:
	VPCMPEQD Y0, Y0, Y0
wide_xnor_row:
	MOVBLZX (SI), AX
	SHRB CL, AL
	MOVQ R15, BX
	NOTB AL
	ANDB BL, AL
	XORB AL, (DI)
	LEAQ 1(SI), R10
	LEAQ 1(DI), R11
	MOVQ R12, BX
	CMPQ BX, $64
	JL wide_xnor_32_chk
wide_xnor_64:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VMOVDQU 31(R10), Y3
	VMOVDQU 32(R10), Y4
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPSLLW X12, Y3, Y3
	VPSRLW X13, Y4, Y4
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPAND Y14, Y3, Y3
	VPAND Y15, Y4, Y4
	VPOR Y2, Y1, Y1
	VPOR Y4, Y3, Y3
	VPXOR (R11), Y1, Y1
	VPXOR 32(R11), Y3, Y3
	VPXOR Y0, Y1, Y1
	VPXOR Y0, Y3, Y3
	VMOVDQU Y1, (R11)
	VMOVDQU Y3, 32(R11)
	ADDQ $64, R10
	ADDQ $64, R11
	SUBQ $64, BX
	CMPQ BX, $64
	JGE wide_xnor_64
wide_xnor_32_chk:
	CMPQ BX, $32
	JL wide_xnor_16_chk
wide_xnor_32:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPOR Y2, Y1, Y1
	VPXOR (R11), Y1, Y1
	VPXOR Y0, Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE wide_xnor_32
wide_xnor_16_chk:
	CMPQ BX, $16
	JL wide_xnor_8_chk
wide_xnor_16:
	VMOVDQU -1(R10), X1
	VMOVDQU (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VPXOR (R11), X1, X1
	VPXOR X0, X1, X1
	VMOVDQU X1, (R11)
	ADDQ $16, R10
	ADDQ $16, R11
	SUBQ $16, BX
wide_xnor_8_chk:
	CMPQ BX, $8
	JL wide_xnor_1_chk
wide_xnor_8:
	VMOVQ -1(R10), X1
	VMOVQ (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVQ (R11), X2
	VPXOR X2, X1, X1
	VPXOR X0, X1, X1
	VMOVQ X1, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
wide_xnor_1_chk:
	TESTQ BX, BX
	JLE wide_xnor_tail
wide_xnor_1:
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	XORB (R11), AL
	NOTB AL
	MOVB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ wide_xnor_1
wide_xnor_tail:
	TESTQ R13, R13
	JZ wide_xnor_next
	TESTQ $0x100, R13
	JZ wide_xnor_tail_prev
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	JMP wide_xnor_tail_apply
wide_xnor_tail_prev:
	MOVBLZX -1(R10), AX
	SHLW $8, AX
	SHRW CL, AX
wide_xnor_tail_apply:
	MOVQ R13, BX
	NOTB AL
	ANDB BL, AL
	XORB AL, (R11)
wide_xnor_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ wide_xnor_row
	VZEROUPPER
	RET

wide_rep_init:
	XORQ $0xFF, R15
wide_rep_row:
	MOVBLZX (SI), AX
	SHRB CL, AL
	MOVQ R15, BX
	ANDB (DI), BL
	ORB AL, BL
	MOVB BL, (DI)
	LEAQ 1(SI), R10
	LEAQ 1(DI), R11
	MOVQ R12, BX
	CMPQ BX, $64
	JL wide_rep_32_chk
wide_rep_64:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VMOVDQU 31(R10), Y3
	VMOVDQU 32(R10), Y4
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPSLLW X12, Y3, Y3
	VPSRLW X13, Y4, Y4
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPAND Y14, Y3, Y3
	VPAND Y15, Y4, Y4
	VPOR Y2, Y1, Y1
	VPOR Y4, Y3, Y3
	VMOVDQU Y1, (R11)
	VMOVDQU Y3, 32(R11)
	ADDQ $64, R10
	ADDQ $64, R11
	SUBQ $64, BX
	CMPQ BX, $64
	JGE wide_rep_64
wide_rep_32_chk:
	CMPQ BX, $32
	JL wide_rep_16_chk
wide_rep_32:
	VMOVDQU -1(R10), Y1
	VMOVDQU (R10), Y2
	VPSLLW X12, Y1, Y1
	VPSRLW X13, Y2, Y2
	VPAND Y14, Y1, Y1
	VPAND Y15, Y2, Y2
	VPOR Y2, Y1, Y1
	VMOVDQU Y1, (R11)
	ADDQ $32, R10
	ADDQ $32, R11
	SUBQ $32, BX
	CMPQ BX, $32
	JGE wide_rep_32
wide_rep_16_chk:
	CMPQ BX, $16
	JL wide_rep_8_chk
wide_rep_16:
	VMOVDQU -1(R10), X1
	VMOVDQU (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVDQU X1, (R11)
	ADDQ $16, R10
	ADDQ $16, R11
	SUBQ $16, BX
wide_rep_8_chk:
	CMPQ BX, $8
	JL wide_rep_1_chk
wide_rep_8:
	VMOVQ -1(R10), X1
	VMOVQ (R10), X2
	VPSLLW X12, X1, X1
	VPSRLW X13, X2, X2
	VPAND X14, X1, X1
	VPAND X15, X2, X2
	VPOR X2, X1, X1
	VMOVQ X1, (R11)
	ADDQ $8, R10
	ADDQ $8, R11
	SUBQ $8, BX
wide_rep_1_chk:
	TESTQ BX, BX
	JLE wide_rep_tail
wide_rep_1:
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	MOVB AL, (R11)
	INCQ R10
	INCQ R11
	DECQ BX
	JNZ wide_rep_1
wide_rep_tail:
	TESTQ R13, R13
	JZ wide_rep_next
	TESTQ $0x100, R13
	JZ wide_rep_tail_prev
	MOVWLZX -1(R10), AX
	ROLW $8, AX
	SHRW CL, AX
	JMP wide_rep_tail_apply
wide_rep_tail_prev:
	MOVBLZX -1(R10), AX
	SHLW $8, AX
	SHRW CL, AX
wide_rep_tail_apply:
	MOVQ R13, BX
	ANDB BL, AL
	NOTB BL
	ANDB (R11), BL
	ORB AL, BL
	MOVB BL, (R11)
wide_rep_next:
	ADDQ R9, SI
	ADDQ R8, DI
	DECQ DX
	JNZ wide_rep_row
	VZEROUPPER
wide_ret:
	RET

DATA bitRev256<>+0(SB)/8, $0xe060a020c0408000
DATA bitRev256<>+8(SB)/8, $0xf070b030d0509010
DATA bitRev256<>+16(SB)/8, $0xe868a828c8488808
DATA bitRev256<>+24(SB)/8, $0xf878b838d8589818
DATA bitRev256<>+32(SB)/8, $0xe464a424c4448404
DATA bitRev256<>+40(SB)/8, $0xf474b434d4549414
DATA bitRev256<>+48(SB)/8, $0xec6cac2ccc4c8c0c
DATA bitRev256<>+56(SB)/8, $0xfc7cbc3cdc5c9c1c
DATA bitRev256<>+64(SB)/8, $0xe262a222c2428202
DATA bitRev256<>+72(SB)/8, $0xf272b232d2529212
DATA bitRev256<>+80(SB)/8, $0xea6aaa2aca4a8a0a
DATA bitRev256<>+88(SB)/8, $0xfa7aba3ada5a9a1a
DATA bitRev256<>+96(SB)/8, $0xe666a626c6468606
DATA bitRev256<>+104(SB)/8, $0xf676b636d6569616
DATA bitRev256<>+112(SB)/8, $0xee6eae2ece4e8e0e
DATA bitRev256<>+120(SB)/8, $0xfe7ebe3ede5e9e1e
DATA bitRev256<>+128(SB)/8, $0xe161a121c1418101
DATA bitRev256<>+136(SB)/8, $0xf171b131d1519111
DATA bitRev256<>+144(SB)/8, $0xe969a929c9498909
DATA bitRev256<>+152(SB)/8, $0xf979b939d9599919
DATA bitRev256<>+160(SB)/8, $0xe565a525c5458505
DATA bitRev256<>+168(SB)/8, $0xf575b535d5559515
DATA bitRev256<>+176(SB)/8, $0xed6dad2dcd4d8d0d
DATA bitRev256<>+184(SB)/8, $0xfd7dbd3ddd5d9d1d
DATA bitRev256<>+192(SB)/8, $0xe363a323c3438303
DATA bitRev256<>+200(SB)/8, $0xf373b333d3539313
DATA bitRev256<>+208(SB)/8, $0xeb6bab2bcb4b8b0b
DATA bitRev256<>+216(SB)/8, $0xfb7bbb3bdb5b9b1b
DATA bitRev256<>+224(SB)/8, $0xe767a727c7478707
DATA bitRev256<>+232(SB)/8, $0xf777b737d7579717
DATA bitRev256<>+240(SB)/8, $0xef6faf2fcf4f8f0f
DATA bitRev256<>+248(SB)/8, $0xff7fbf3fdf5f9f1f
GLOBL bitRev256<>(SB), (RODATA|NOPTR), $256

DATA rgbaAlphaMask<>+0(SB)/8, $0xff000000ff000000
DATA rgbaAlphaMask<>+8(SB)/8, $0xff000000ff000000
DATA rgbaAlphaMask<>+16(SB)/8, $0xff000000ff000000
DATA rgbaAlphaMask<>+24(SB)/8, $0xff000000ff000000
GLOBL rgbaAlphaMask<>(SB), (RODATA|NOPTR), $32

DATA rgbaShufRB<>+0(SB)/8, $0x8006800480028000
DATA rgbaShufRB<>+8(SB)/8, $0x800e800c800a8008
DATA rgbaShufRB<>+16(SB)/8, $0x8006800480028000
DATA rgbaShufRB<>+24(SB)/8, $0x800e800c800a8008
GLOBL rgbaShufRB<>(SB), (RODATA|NOPTR), $32

DATA rgbaShufGG<>+0(SB)/8, $0x8005800580018001
DATA rgbaShufGG<>+8(SB)/8, $0x800d800d80098009
DATA rgbaShufGG<>+16(SB)/8, $0x8005800580018001
DATA rgbaShufGG<>+24(SB)/8, $0x800d800d80098009
GLOBL rgbaShufGG<>(SB), (RODATA|NOPTR), $32

DATA rgbaCoefRB<>+0(SB)/8, $0x1d2f4c8b1d2f4c8b
DATA rgbaCoefRB<>+8(SB)/8, $0x1d2f4c8b1d2f4c8b
DATA rgbaCoefRB<>+16(SB)/8, $0x1d2f4c8b1d2f4c8b
DATA rgbaCoefRB<>+24(SB)/8, $0x1d2f4c8b1d2f4c8b
GLOBL rgbaCoefRB<>(SB), (RODATA|NOPTR), $32

DATA rgbaCoefGG<>+0(SB)/8, $0x4b234b234b234b23
DATA rgbaCoefGG<>+8(SB)/8, $0x4b234b234b234b23
DATA rgbaCoefGG<>+16(SB)/8, $0x4b234b234b234b23
DATA rgbaCoefGG<>+24(SB)/8, $0x4b234b234b234b23
GLOBL rgbaCoefGG<>(SB), (RODATA|NOPTR), $32

TEXT ·binarizeGrayRowAVX2(SB), NOSPLIT, $0-25
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ fullBytes+16(FP), CX
	MOVBLZX threshold+24(FP), AX
	ANDQ $-4, CX
	CMPQ CX, $4
	JL bin_gray_ret
	LEAQ bitRev256<>(SB), R12
	MOVL $0x80, DX
	VMOVD DX, X4
	VPBROADCASTB X4, Y4
	XORL $0x80, AX
	VMOVD AX, X5
	VPBROADCASTB X5, Y5
bin_gray_loop:
	VMOVDQU (SI), Y0
	VPXOR Y4, Y0, Y0
	VPCMPGTB Y0, Y5, Y0
	VPMOVMSKB Y0, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, (DI)
	SHRL $8, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, 1(DI)
	SHRL $8, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, 2(DI)
	SHRL $8, AX
	MOVB (R12)(AX*1), AL
	MOVB AL, 3(DI)
	ADDQ $32, SI
	ADDQ $4, DI
	SUBQ $4, CX
	JNZ bin_gray_loop
	VZEROUPPER
bin_gray_ret:
	RET

TEXT ·binarizeRGBARowAVX2(SB), NOSPLIT, $0-40
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ fullBytes+16(FP), CX
	MOVL threshS+24(FP), AX
	XORQ R8, R8
	TESTQ CX, CX
	JLE bin_rgba_ret
	LEAQ bitRev256<>(SB), R12
	VMOVD AX, X5
	VPBROADCASTD X5, Y5
	VMOVDQU rgbaAlphaMask<>(SB), Y6
	VPXOR Y7, Y7, Y7
	VMOVDQU rgbaShufRB<>(SB), Y8
	VMOVDQU rgbaShufGG<>(SB), Y9
	VMOVDQU rgbaCoefRB<>(SB), Y10
	VMOVDQU rgbaCoefGG<>(SB), Y11
bin_rgba_loop:
	VMOVDQU (SI), Y0
	VPAND Y6, Y0, Y1
	VPCMPEQD Y6, Y1, Y2
	VPCMPEQD Y7, Y1, Y3
	VPOR Y2, Y3, Y3
	VMOVMSKPS Y3, AX
	CMPL AX, $0xFF
	JNE bin_rgba_done
	VPSHUFB Y8, Y0, Y1
	VPSHUFB Y9, Y0, Y3
	VPMADDWD Y10, Y1, Y1
	VPMADDWD Y11, Y3, Y3
	VPADDD Y3, Y1, Y1
	VPCMPGTD Y1, Y5, Y1
	VPAND Y2, Y1, Y1
	VMOVMSKPS Y1, AX
	MOVB (R12)(AX*1), AL
	MOVB AL, (DI)
	ADDQ $32, SI
	INCQ DI
	INCQ R8
	DECQ CX
	JNZ bin_rgba_loop
bin_rgba_done:
	VZEROUPPER
bin_rgba_ret:
	MOVQ R8, ret+32(FP)
	RET

TEXT ·packRGBARowAVX2(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ fullBytes+16(FP), CX
	XORQ R8, R8
	TESTQ CX, CX
	JLE pack_rgba_ret
	LEAQ bitRev256<>(SB), R12
	VMOVDQU rgbaAlphaMask<>(SB), Y6
	VPCMPEQD Y7, Y7, Y7
	CMPQ CX, $2
	JL pack_rgba_1_chk
pack_rgba_2:
	VMOVDQU (SI), Y0
	VMOVDQU 32(SI), Y3
	VPCMPEQD Y6, Y0, Y1
	VPCMPEQD Y7, Y0, Y2
	VPCMPEQD Y6, Y3, Y4
	VPCMPEQD Y7, Y3, Y5
	VPOR Y1, Y2, Y2
	VPOR Y4, Y5, Y5
	VPAND Y2, Y5, Y5
	VMOVMSKPS Y5, AX
	CMPL AX, $0xFF
	JNE pack_rgba_1_chk
	VMOVMSKPS Y1, AX
	VMOVMSKPS Y4, BX
	MOVB (R12)(AX*1), AL
	MOVB (R12)(BX*1), BL
	MOVB AL, (DI)
	MOVB BL, 1(DI)
	ADDQ $64, SI
	ADDQ $2, DI
	ADDQ $2, R8
	SUBQ $2, CX
	CMPQ CX, $2
	JGE pack_rgba_2
pack_rgba_1_chk:
	TESTQ CX, CX
	JLE pack_rgba_done
pack_rgba_1:
	VMOVDQU (SI), Y0
	VPCMPEQD Y6, Y0, Y1
	VPCMPEQD Y7, Y0, Y2
	VPOR Y1, Y2, Y2
	VMOVMSKPS Y2, AX
	CMPL AX, $0xFF
	JNE pack_rgba_done
	VMOVMSKPS Y1, AX
	MOVB (R12)(AX*1), AL
	MOVB AL, (DI)
	ADDQ $32, SI
	INCQ DI
	INCQ R8
	DECQ CX
	JNZ pack_rgba_1
pack_rgba_done:
	VZEROUPPER
pack_rgba_ret:
	MOVQ R8, ret+24(FP)
	RET

TEXT ·packGrayRowAVX2(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ fullBytes+16(FP), CX
	XORQ R8, R8
	ANDQ $-4, CX
	CMPQ CX, $4
	JL pack_gray_ret
	LEAQ bitRev256<>(SB), R12
	VPXOR Y6, Y6, Y6
	VPCMPEQD Y7, Y7, Y7
pack_gray_loop:
	VMOVDQU (SI), Y0
	VPCMPEQB Y6, Y0, Y1
	VPCMPEQB Y7, Y0, Y2
	VPOR Y1, Y2, Y2
	VPMOVMSKB Y2, AX
	CMPL AX, $-1
	JNE pack_gray_done
	VPMOVMSKB Y1, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, (DI)
	SHRL $8, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, 1(DI)
	SHRL $8, AX
	MOVBLZX AL, BX
	MOVB (R12)(BX*1), BL
	MOVB BL, 2(DI)
	SHRL $8, AX
	MOVB (R12)(AX*1), AL
	MOVB AL, 3(DI)
	ADDQ $32, SI
	ADDQ $4, DI
	ADDQ $4, R8
	SUBQ $4, CX
	JNZ pack_gray_loop
pack_gray_done:
	VZEROUPPER
pack_gray_ret:
	MOVQ R8, ret+24(FP)
	RET
