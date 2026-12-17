// Minimal host with its own C ABI. Only this client knows the export name.
#include "jit/native/loader.h"

using namespace llvm;

static Error validate(Module &M) {
  auto *F = M.getFunction("register_callback");
  auto &C = M.getContext();
  auto *P = PointerType::getUnqual(C);
  auto *Ty = FunctionType::get(Type::getVoidTy(C), {P, P}, false);
  if (!F || F->isDeclaration() || !F->hasExternalLinkage() ||
      F->getCallingConv() != CallingConv::C || F->getFunctionType() != Ty)
    return createStringError("invalid register_callback export");
  return Error::success();
}

static int called;
extern "C" void notify() { ++called; }

int main(int argc, char **argv) {
  ExitOnError check;
  auto *J = check(llgo::loadLibrary(argv[1], argc, argv, validate));
  auto connect = check(J->lookup("register_callback"))
                     .toPtr<void(void (*)(), int (**)(int))>();
  int (*callback)(int) = nullptr;
  connect(notify, &callback);
  if (called != 1 || !callback || callback(40) != 42)
    return 1;
  auto second = llgo::loadLibrary(argv[1], argc, argv, validate);
  if (second)
    return 2;
  return toString(second.takeError()).find("already loaded") ==
         std::string::npos;
}
