#include "loader.h"
#include "../../internal/jit/runner/gc_roots.h"
#include "../../internal/jit/runner/image.h"
#include "llvm/ExecutionEngine/Orc/ExecutionUtils.h"
#include "llvm/ExecutionEngine/Orc/LLJIT.h"
#include "llvm/IR/Module.h"
#include "llvm/IR/Verifier.h"
#include "llvm/IRReader/IRReader.h"
#include "llvm/Support/MemoryBuffer.h"
#include "llvm/Support/Path.h"
#include "llvm/Support/SourceMgr.h"
#include "llvm/Support/TargetSelect.h"

#include <atomic>

using namespace llvm;
using namespace llvm::orc;

static Expected<ThreadSafeModule> readModule(MemoryBufferRef Input,
                                             const Triple &Host, bool IsEntry) {
  auto Context = std::make_unique<LLVMContext>();
  SMDiagnostic Diagnostic;
  auto M = parseIR(Input, Diagnostic, *Context);
  if (!M) {
    std::string Message;
    raw_string_ostream OS(Message);
    Diagnostic.print(nullptr, OS);
    return createStringError("%s", Message.c_str());
  }

  // LLGo emits apple-macosx, whereas LLJIT can report apple-darwin.
  Triple Target = M->getTargetTriple();
  if (Target.isMacOSX() && Host.isMacOSX())
    Target.setOSName(Host.getOSName());
  if (!Target.empty() && !Target.isCompatibleWith(Host))
    return createStringError("module target %s is incompatible with host %s",
                             M->getTargetTriple().str().c_str(),
                             Host.str().c_str());

  if (verifyModule(*M, &errs()))
    return createStringError("invalid LLVM module");

  if (!IsEntry)
    return ThreadSafeModule(std::move(M), std::move(Context));

  // Never fall through to a host-process definition of main. Check the ABI
  // before casting the lookup result to a function pointer.
  auto *Main = M->getFunction("main");
  auto *Int = Type::getInt32Ty(*Context);
  auto *Ptr = PointerType::getUnqual(*Context);
  if (!Main || Main->isDeclaration() || !Main->hasExternalLinkage() ||
      Main->getCallingConv() != CallingConv::C ||
      Main->getFunctionType() != FunctionType::get(Int, {Int, Ptr}, false))
    return createStringError(
        "expected a C entry definition i32 @main(i32, ptr)");

  return ThreadSafeModule(std::move(M), std::move(Context));
}

namespace {
struct Library {
  StringRef Directory;
  llgo::ValidateEntry Validate;
  LLJIT *Instance = nullptr;
};
} // namespace

static Expected<int> run(MemoryBufferRef Input, ArrayRef<char *> Inputs,
                         int Argc, char **Argv, llgo::Image *Image = nullptr,
                         Library *Host = nullptr) {
  if (InitializeNativeTarget() || InitializeNativeTargetAsmPrinter() ||
      InitializeNativeTargetAsmParser())
    return createStringError("cannot initialize native target");
  LLJITBuilder Builder;
#ifdef __APPLE__
  // Use the same Mach-O thread-local ABI for IR and native archives.
  // The default JIT target would call __emutls_get_address from the IR.
  auto Target = JITTargetMachineBuilder::detectHost();
  if (!Target)
    return Target.takeError();
  Target->getOptions().EmulatedTLS = false;
  Builder.setJITTargetMachineBuilder(std::move(*Target));
  if (Host) {
    // Materialize the two IR modules concurrently while linking archives.
    Builder.setNumCompileThreads(2);
    SmallString<256> Runtime(Host->Directory);
    sys::path::append(Runtime, "liborc_rt_osx.a");
    Builder.setPlatformSetUp(ExecutorNativePlatform(Runtime.str().str()));
  } else {
#ifdef LLGO_ORC_RUNTIME
    Builder.setPlatformSetUp(ExecutorNativePlatform(LLGO_ORC_RUNTIME));
#else
    return createStringError("missing ORC runtime for standalone execution");
#endif
  }
#endif
  auto JIT = Builder.create();
  if (!JIT)
    return JIT.takeError();
  auto &J = **JIT;
  // ORC reports the unresolved symbol here. The lookup failure alone may
  // only name the function that could not be materialized.
  J.getExecutionSession().setErrorReporter([](Error Err) {
    logAllUnhandledErrors(std::move(Err), errs(), "llgo-jit: ");
  });

  auto &JD = J.getMainJITDylib();
  size_t EntrySize = 0;
  StringRef GCInit;
  auto AddLibrary = [&](StringRef Path) -> Error {
    auto Generator = DynamicLibrarySearchGenerator::Load(
        Path.str().c_str(), J.getDataLayout().getGlobalPrefix());
    if (!Generator)
      return Generator.takeError();
    JD.addGenerator(std::move(*Generator));
    return Error::success();
  };
  for (const auto *Arg : Inputs) {
    StringRef Path(Arg);
    if (Path.consume_front("--entry-size=")) {
      if (EntrySize || Path.getAsInteger(10, EntrySize) || !EntrySize ||
          EntrySize >= Input.getBufferSize())
        return createStringError("invalid entry module size");
    } else if (Path.consume_front("--gc-init=")) {
      if (!GCInit.empty() || Path.empty())
        return createStringError("invalid GC initializer");
      GCInit = Path;
    } else if (Path.consume_front("--dylib=")) {
      if (auto Err = AddLibrary(Path))
        return std::move(Err);
    } else {
      auto Generator =
          StaticLibraryDefinitionGenerator::Load(J.getObjLinkingLayer(), Arg);
      if (!Generator)
        return Generator.takeError();
      JD.addGenerator(std::move(*Generator));
    }
  }

  if (Image) {
    GCInit = Image->GCInit;
    for (auto Archive : Image->Archives) {
      auto Generator = StaticLibraryDefinitionGenerator::Create(
          J.getObjLinkingLayer(),
          MemoryBuffer::getMemBuffer(Archive, "archive", false));
      if (!Generator)
        return Generator.takeError();
      JD.addGenerator(std::move(*Generator));
    }
    for (auto Path : Image->Libraries) {
      SmallString<256> GC;
      if (Path == "libgc.dylib") {
        if (Host) {
          GC = Host->Directory;
          sys::path::append(GC, Path);
          Path = GC;
        } else {
          Path = "@rpath/libgc.dylib";
        }
      }
      if (auto Err = AddLibrary(Path))
        return std::move(Err);
    }
  }
  std::shared_ptr<llgo::GCRoots> Roots;
  if (!GCInit.empty()) {
    auto *Layer = dyn_cast<ObjectLinkingLayer>(&J.getObjLinkingLayer());
    if (!Layer)
      return createStringError("GC registration requires JITLink");
    Roots = std::make_shared<llgo::GCRoots>(JD);
    Layer->addPlugin(Roots);
  }

  auto AddModule = [&](MemoryBufferRef Buffer, bool IsEntry) -> Error {
    auto Module = readModule(Buffer, J.getTargetTriple(), IsEntry);
    if (!Module)
      return Module.takeError();
    if (Host && IsEntry) {
      if (auto Err = Module->withModuleDo(Host->Validate))
        return Err;
    }
    return J.addIRModule(std::move(*Module));
  };
  if (Image || EntrySize) {
    // The IR parser requires a NUL terminator after each buffer.
    auto Entry = MemoryBuffer::getMemBufferCopy(
        Image ? Image->Entry : Input.getBuffer().take_front(EntrySize),
        "entry");
    if (auto Err = AddModule(Entry->getMemBufferRef(), true))
      return std::move(Err);
    auto Main = MemoryBuffer::getMemBufferCopy(
        Image ? Image->Main : Input.getBuffer().drop_front(EntrySize), "main");
    if (auto Err = AddModule(Main->getMemBufferRef(), false))
      return std::move(Err);
  } else if (auto Err = AddModule(Input, true))
    return std::move(Err);
  auto Entry = J.lookup("main");
  if (!Entry)
    return Entry.takeError();
  if (Host) {
    // GC roots and code survive until process exit. Once initialization
    // starts, even a failed library cannot safely be replaced.
    static std::atomic_flag Started = ATOMIC_FLAG_INIT;
    if (Started.test_and_set())
      return createStringError("a library is already loaded");
  }
  if (Roots) {
    auto Configure = J.lookup(GCInit);
    if (!Configure)
      return Configure.takeError();
    auto AddRoots = J.lookup("GC_add_roots");
    if (!AddRoots)
      return AddRoots.takeError();

    // GC_add_roots can initialize BDWGC. Run LLGo's allocation-free
    // marker configuration first on the main thread.
    Configure->toPtr<void()>()();
    // BDWGC may merge root ranges. Keep the code and data mapped until
    // process exit, including while other goroutines and exit handlers run.
    JIT->release();
    if (Image)
      Image->File.release(); // Archive generators borrow the mapping.
    Roots->activate(AddRoots->toPtr<void(void *, void *)>());
  }
  if (auto Err = J.initialize(JD))
    return std::move(Err);
  int Status = Entry->toPtr<int(int, char **)>()(Argc, Argv);
  if (Host) {
    if (Status)
      return createStringError("library runtime initialization failed");
    // Every library requires GC registration, which keeps J mapped.
    Host->Instance = &J;
    return Status;
  }
  if (auto Err = J.deinitialize(JD))
    return std::move(Err);
  return Status;
}

Expected<int> llgo::runProgram(MemoryBufferRef Input, ArrayRef<char *> Inputs,
                               int Argc, char **Argv) {
  return run(Input, Inputs, Argc, Argv);
}

Expected<int> llgo::runImage(StringRef Path, int Argc, char **Argv) {
  auto Image = ImageReader().load(Path, ImageKind::Executable);
  if (!Image)
    return Image.takeError();
  return run({}, {}, Argc, Argv, &*Image);
}

Expected<LLJIT *> llgo::loadLibrary(StringRef Path, int Argc, char **Argv,
                                    ValidateEntry Validate) {
  if (!Validate)
    return createStringError("missing library entry validator");
  auto Image = ImageReader().load(Path, ImageKind::Library);
  if (!Image)
    return Image.takeError();
  Library Host{sys::path::parent_path(Path), Validate};
  auto Status = run({}, {}, Argc, Argv, &*Image, &Host);
  if (!Status)
    return Status.takeError();
  return Host.Instance;
}
