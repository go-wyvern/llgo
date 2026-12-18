target datalayout = "e-m:e-p:32:32-i64:64-n32:64-S128"
target triple = "wasm32-unknown-emscripten"

@new = internal constant [52 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.New\00"
@add = internal constant [4 x i8] c"Add\00"
declare i64 @llgo_invoke(ptr, i64, i64, i64, i64, i64)

define i64 @main.main() {
  %obj = call i64 @llgo_invoke(ptr @new, i64 0, i64 36, i64 0, i64 0, i64 0)
  %first = call i64 @llgo_invoke(ptr @add, i64 %obj, i64 4, i64 0, i64 0, i64 0)
  %second = call i64 @llgo_invoke(ptr @add, i64 %obj, i64 2, i64 0, i64 0, i64 0)
  ret i64 %second
}
