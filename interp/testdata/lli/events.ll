target datalayout = "e-m:e-p:32:32-i64:64-n32:64-S128"
target triple = "wasm32-unknown-emscripten"

@new = internal constant [52 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.New\00"
@add = internal constant [4 x i8] c"Add\00"
declare i64 @llgo_invoke(ptr, i64, i64, i64, i64, i64)

@sub = internal constant [58 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.Subscribe\00"
@wait = internal constant [62 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.WaitNextFrame\00"
@fail = internal constant [54 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.Raise\00"
@send = internal constant [53 x i8] c"github.com/xgo-dev/llgo/interp/testdata/lli/api.Send\00"
@state = global i64 0
@cb = internal constant [8 x i8] c"handler\00"

declare i64 @llgo_closure(ptr, i64, i64, i64, i64)

define i64 @main.main() {
  %obj = call i64 @llgo_invoke(ptr @new, i64 0, i64 38, i64 0, i64 0, i64 0)
  %fn = call i64 @llgo_closure(ptr @cb, i64 %obj, i64 0, i64 0, i64 0)
  call i64 @llgo_invoke(ptr @sub, i64 0, i64 %fn, i64 0, i64 0, i64 0)
  store i64 37, ptr @state
  call i64 @llgo_invoke(ptr @send, i64 0, i64 2, i64 0, i64 0, i64 0)
  %result = load i64, ptr @state
  ret i64 %result
}

define i64 @handler(i64 %obj, i64, i64, i64, i64 %n, i64) {
  %bad = icmp slt i64 %n, 0
  br i1 %bad, label %fail, label %ok
fail:
  call i64 @llgo_invoke(ptr @fail, i64 0, i64 0, i64 0, i64 0, i64 0)
  ret i64 0
ok:
  call i64 @llgo_invoke(ptr @wait, i64 0, i64 0, i64 0, i64 0, i64 0)
  %value = call i64 @llgo_invoke(ptr @add, i64 %obj, i64 %n, i64 0, i64 0, i64 0)
  %last = load i64, ptr @state
  %next = add i64 %last, %n
  store i64 %next, ptr @state
  ret i64 %value
}
