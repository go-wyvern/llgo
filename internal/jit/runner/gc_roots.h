// Writable globals in JITLink allocations are invisible to the system
// loader's image enumeration. Track both IR objects and archive members.
#pragma once

#include "llvm/ADT/AddressRanges.h"
#include "llvm/ADT/DenseMap.h"
#include "llvm/ExecutionEngine/Orc/ObjectLinkingLayer.h"
#include <mutex>

namespace llgo {
class GCRoots final : public llvm::orc::ObjectLinkingLayer::Plugin {
  using MR = llvm::orc::MaterializationResponsibility;
  using JD = llvm::orc::JITDylib;
  using Key = llvm::orc::ResourceKey;
  using Ranges = llvm::AddressRanges;
  using AddRootsFn = void (*)(void *, void *);

  JD &Program;
  std::mutex Mutex;
  // Fixups give us final addresses, but the allocation may still fail.
  // Keep each object's ranges private until JITLink confirms emission.
  llvm::DenseMap<MR *, Ranges> Pending;
  Ranges Ready;
  AddRootsFn AddRoots = nullptr;

  void publish(const Ranges &Rs) {
    for (const auto &R : Rs)
      AddRoots(llvm::orc::ExecutorAddr(R.start()).toPtr<void *>(),
               llvm::orc::ExecutorAddr(R.end()).toPtr<void *>());
  }

public:
  explicit GCRoots(JD &Program) : Program(Program) {}

  void modifyPassConfig(MR &M, llvm::jitlink::LinkGraph &,
                        llvm::jitlink::PassConfiguration &Config) override {
    if (&M.getTargetJITDylib() != &Program)
      return;
    Config.PostFixupPasses.push_back([this, &M](llvm::jitlink::LinkGraph &G) {
      using namespace llvm;
      using namespace llvm::orc;
      // AddressRanges coalesces adjacent or overlapping section spans.
      // Mach-O JITLink can place __TEXT constants and unwind tables in
      // writable allocations. They cannot hold mutable Go globals.
      Ranges Rs;
      for (auto &S : G.sections()) {
        if (S.getMemLifetime() != MemLifetime::Standard ||
            S.getMemProt() != (MemProt::Read | MemProt::Write) ||
            S.getName().starts_with("__TEXT,"))
          continue;
        jitlink::SectionRange R(S);
        Rs.insert({R.getStart().getValue(), R.getEnd().getValue()});
      }
      std::lock_guard<std::mutex> Lock(Mutex);
      Pending[&M] = std::move(Rs);
      return llvm::Error::success();
    });
  }

  llvm::Error notifyEmitted(MR &M) override {
    std::lock_guard<std::mutex> Lock(Mutex);
    auto I = Pending.find(&M);
    if (I == Pending.end())
      return llvm::Error::success();

    if (AddRoots) {
      // ORC can pull in additional archive members during initialization.
      publish(I->second);
    } else {
      for (auto R : I->second)
        Ready.insert(R);
    }
    Pending.erase(I);
    return llvm::Error::success();
  }

  llvm::Error notifyFailed(MR &M) override {
    std::lock_guard<std::mutex> Lock(Mutex);
    Pending.erase(&M);
    return llvm::Error::success();
  }

  // The runner keeps every registered allocation until process exit.
  llvm::Error notifyRemovingResources(JD &, Key) override {
    return llvm::Error::success();
  }
  void notifyTransferringResources(JD &, Key, Key) override {}

  // Called once on the main thread after LLGo configures the collector
  // and before ORC runs the program's constructors.
  void activate(AddRootsFn Fn) {
    std::lock_guard<std::mutex> Lock(Mutex);
    AddRoots = Fn;
    publish(Ready);
    Ready = {};
  }
};
} // namespace llgo
