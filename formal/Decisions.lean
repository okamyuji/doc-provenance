set_option warningAsError true

namespace Decisions

inductive Stage where
  | missing | blocked | invalid | valid
  deriving DecidableEq

inductive Binding where
  | matched | mismatch | unknown
  deriving DecidableEq

inductive Chain where
  | trusted | unknown
  deriving DecidableEq

inductive Status where
  | notFound | indeterminate | invalid | verified | untrusted
  deriving DecidableEq

def classify : Stage → Binding → Chain → Status
  | .missing, _, _ => .notFound
  | .blocked, _, _ => .indeterminate
  | .invalid, _, _ => .invalid
  | .valid, .mismatch, _ => .invalid
  | .valid, .unknown, _ => .indeterminate
  | .valid, .matched, .trusted => .verified
  | .valid, .matched, .unknown => .untrusted

def replay (sameRequest sameImage sameTrust : Bool) : Bool :=
  sameRequest && sameImage && sameTrust

theorem verified_iff (stage : Stage) (binding : Binding) (chain : Chain) :
    classify stage binding chain = .verified ↔
      stage = .valid ∧ binding = .matched ∧ chain = .trusted := by
  cases stage <;> cases binding <;> cases chain <;> decide

theorem not_found_iff (stage : Stage) (binding : Binding) (chain : Chain) :
    classify stage binding chain = .notFound ↔ stage = .missing := by
  cases stage <;> cases binding <;> cases chain <;> decide

theorem blocked_is_indeterminate (binding : Binding) (chain : Chain) :
    classify .blocked binding chain = .indeterminate := rfl

theorem mismatch_cannot_be_verified (chain : Chain) :
    classify .valid .mismatch chain = .invalid := rfl

theorem replay_iff (sameRequest sameImage sameTrust : Bool) :
    replay sameRequest sameImage sameTrust = true ↔
      sameRequest = true ∧ sameImage = true ∧ sameTrust = true := by
  cases sameRequest <;> cases sameImage <;> cases sameTrust <;> decide

private def statusName : Status → String
  | .notFound => "not_found"
  | .indeterminate => "indeterminate"
  | .invalid => "invalid"
  | .verified => "verified"
  | .untrusted => "untrusted"

def printVectors : IO Unit := do
  let stages := [(Stage.missing, "missing"), (.blocked, "blocked"),
    (.invalid, "invalid"), (.valid, "valid")]
  let bindings := [(Binding.matched, "matched"), (.mismatch, "mismatch"), (.unknown, "unknown")]
  let chains := [(Chain.trusted, "trusted"), (.unknown, "unknown")]
  for (stage, stageName) in stages do
    for (binding, bindingName) in bindings do
      for (chain, chainName) in chains do
        IO.println s!"C\t{stageName}\t{bindingName}\t{chainName}\t{statusName (classify stage binding chain)}"
  for sameRequest in [false, true] do
    for sameImage in [false, true] do
      for sameTrust in [false, true] do
        IO.println s!"R\t{sameRequest}\t{sameImage}\t{sameTrust}\t{replay sameRequest sameImage sameTrust}"

end Decisions

def main : IO Unit := Decisions.printVectors
