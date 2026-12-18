; ModuleID = 'main'
source_filename = "main"
target datalayout = "e-m:e-p:32:32-p10:8:8-p20:8:8-i64:64-i128:128-f128:64-n32:64-S128-ni:1:10:20"
target triple = "wasm32-unknown-emscripten"

@"main.init$guard" = global i1 false, align 1

; Function Attrs: noinline null_pointer_is_valid optsize
define i32 @main.Mix(i32 %0, i32 %1) #0 {
_llgo_0:
  br label %_llgo_1

_llgo_1:                                          ; preds = %_llgo_2, %_llgo_0
  %2 = phi i32 [ %1, %_llgo_0 ], [ %14, %_llgo_2 ]
  %3 = phi i32 [ 0, %_llgo_0 ], [ %15, %_llgo_2 ]
  %4 = icmp ult i32 %3, %0
  br i1 %4, label %_llgo_2, label %_llgo_3

_llgo_2:                                          ; preds = %_llgo_1
  %5 = shl i32 %2, 13
  %6 = select i1 false, i32 0, i32 %5
  %7 = xor i32 %2, %6
  %8 = lshr i32 %7, 17
  %9 = select i1 false, i32 0, i32 %8
  %10 = xor i32 %7, %9
  %11 = shl i32 %10, 5
  %12 = select i1 false, i32 0, i32 %11
  %13 = xor i32 %10, %12
  %14 = add i32 %13, %3
  %15 = add i32 %3, 1
  br label %_llgo_1

_llgo_3:                                          ; preds = %_llgo_1
  ret i32 %2
}

; Function Attrs: null_pointer_is_valid optsize
define void @main.init() #1 {
_llgo_0:
  %0 = load i1, ptr @"main.init$guard", align 1
  br i1 %0, label %_llgo_2, label %_llgo_1

_llgo_1:                                          ; preds = %_llgo_0
  store i1 true, ptr @"main.init$guard", align 1
  br label %_llgo_2

_llgo_2:                                          ; preds = %_llgo_1, %_llgo_0
  ret void
}

; Function Attrs: null_pointer_is_valid optsize
define void @main.main() #1 {
_llgo_0:
  %0 = call i32 @main.Mix(i32 10000, i32 42)
  %1 = zext i32 %0 to i64
  call void @"github.com/xgo-dev/llgo/runtime/internal/runtime.PrintUint"(i64 %1)
  call void @"github.com/xgo-dev/llgo/runtime/internal/runtime.PrintByte"(i8 10)
  ret void
}

; Function Attrs: null_pointer_is_valid
declare void @"github.com/xgo-dev/llgo/runtime/internal/runtime.PrintUint"(i64) #2

; Function Attrs: null_pointer_is_valid
declare void @"github.com/xgo-dev/llgo/runtime/internal/runtime.PrintByte"(i8) #2

attributes #0 = { noinline null_pointer_is_valid optsize "disable-tail-calls"="true" }
attributes #1 = { null_pointer_is_valid optsize }
attributes #2 = { null_pointer_is_valid }
