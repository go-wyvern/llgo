// Reader for the versioned, length-prefixed release format in ../image.go.
// Images are trusted native code. SHA-256 detects accidental corruption.
#pragma once

#include "llvm/Config/llvm-config.h"
#include "llvm/Support/Endian.h"
#include "llvm/Support/MemoryBuffer.h"
#include "llvm/Support/SHA256.h"
#include <vector>

namespace llgo {

enum class ImageKind : uint32_t { Executable = 0, Library = 1 };

struct Image {
  std::unique_ptr<llvm::MemoryBuffer> File;
  llvm::StringRef Entry, Main, GCInit;
  std::vector<llvm::StringRef> Archives, Libraries;
};

class ImageReader {
  llvm::StringRef Input;
  bool Valid = true;

  uint32_t count() {
    if (Input.size() < 4) {
      Valid = false;
      return 0;
    }
    auto N = llvm::support::endian::read32le(Input.data());
    Input = Input.drop_front(4);
    return N;
  }
  llvm::StringRef bytes() {
    auto N = count();
    if (N > Input.size()) {
      Valid = false;
      return {};
    }
    auto Result = Input.take_front(N);
    Input = Input.drop_front(N);
    return Result;
  }
  bool list(std::vector<llvm::StringRef> &Out) {
    auto N = count();
    if (N > 65536)
      return false;
    for (uint32_t I = 0; I < N; ++I) {
      auto Item = bytes();
      if (Item.empty())
        return false;
      Out.push_back(Item);
    }
    return Valid;
  }

public:
  llvm::Expected<Image> load(llvm::StringRef Path, ImageKind Kind) {
    using namespace llvm;
    auto File = MemoryBuffer::getFile(Path, false, false);
    if (!File)
      return createFileError(Path, File.getError());
    Image I;
    I.File = std::move(*File);
    auto Data = I.File->getBuffer();
    if (Data.size() < 40)
      return createStringError("truncated LLGo image");
    Input = Data.drop_back(32);
    SHA256 State;
    State.update(Input);
    auto Hash = State.final();
    if (Data.take_back(32) !=
        StringRef(reinterpret_cast<const char *>(Hash.data()), Hash.size()))
      return createStringError("LLGo image checksum mismatch");
    if (!Input.consume_front("LLGOIR01") || bytes() != "darwin/arm64" ||
        count() != LLVM_VERSION_MAJOR || count() != uint32_t(Kind))
      return createStringError(
          "incompatible LLGo image version, target or host");
    I.GCInit = bytes();
    I.Entry = bytes();
    I.Main = bytes();
    if (I.Entry.empty() || I.Main.empty() || I.GCInit.contains('\0') ||
        (Kind == ImageKind::Library && I.GCInit.empty()) || !list(I.Archives) ||
        !list(I.Libraries) || !Input.empty())
      return createStringError("invalid LLGo image contents");
    for (auto Lib : I.Libraries)
      if (Lib != "/System/Library/Frameworks/Security.framework/Security" &&
          Lib != "/System/Library/Frameworks/CoreFoundation.framework/"
                 "CoreFoundation" &&
          (Lib.contains('/') || Lib.contains('\0') || !Lib.ends_with(".dylib")))
        return createStringError("invalid LLGo image library name");
    return I;
  }
};

} // namespace llgo
