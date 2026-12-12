-------------------------- MODULE DocProvenance --------------------------
EXTENDS FiniteSets

CONSTANT CompareDeployment

Workers == {"a", "b"}
Inputs == {"first", "second"}
Facts == {"missing", "blocked", "invalid", "untrusted", "unbound", "verified"}
Deployments == {"v1", "v2"}
Output == [worker : Workers, deployment : Deployments, rows : [Inputs -> Facts]]
Empty == [worker |-> "none", deployment |-> "none",
          rows |-> [i \in Inputs |-> "pending"]]

VARIABLES rows, phase, saved, approval, deployments
vars == <<rows, phase, saved, approval, deployments>>

Init ==
    /\ rows = [w \in Workers |-> [i \in Inputs |-> "pending"]]
    /\ phase = [w \in Workers |-> "running"]
    /\ saved = Empty
    /\ approval = {}
    /\ deployments \in [Workers -> Deployments]

Inspect(w, i, result) ==
    /\ phase[w] = "running"
    /\ rows[w][i] = "pending"
    /\ rows' = [rows EXCEPT ![w][i] = result]
    /\ UNCHANGED <<phase, saved, approval, deployments>>

Cancel(w) ==
    /\ phase[w] = "running"
    /\ phase' = [phase EXCEPT ![w] = "cancelled"]
    /\ UNCHANGED <<rows, saved, approval, deployments>>

Publish(w, acknowledged) ==
    /\ phase[w] = "running"
    /\ \A i \in Inputs : rows[w][i] # "pending"
    /\ saved = Empty
    /\ saved' = [worker |-> w, deployment |-> deployments[w], rows |-> rows[w]]
    /\ phase' = [phase EXCEPT ![w] =
                    IF acknowledged THEN "committed" ELSE "uncertain"]
    /\ approval' = IF acknowledged THEN approval \cup {w} ELSE approval
    /\ UNCHANGED <<rows, deployments>>

Observe(w) ==
    /\ saved # Empty
    /\ phase[w] \in {"running", "uncertain"}
    /\ phase[w] = "uncertain" \/ (\A i \in Inputs : rows[w][i] # "pending")
    /\ IF (~CompareDeployment \/ saved.deployment = deployments[w])
          THEN /\ phase' = [phase EXCEPT ![w] = "committed"]
               /\ approval' = approval \cup {w}
          ELSE /\ phase' = [phase EXCEPT ![w] = "conflict"]
               /\ UNCHANGED approval
    /\ UNCHANGED <<rows, saved, deployments>>

Quiesce == /\ \A w \in Workers : phase[w] \notin {"running", "uncertain"}
           /\ UNCHANGED vars

Next ==
    \/ \E w \in Workers, i \in Inputs, r \in Facts : Inspect(w, i, r)
    \/ \E w \in Workers : Cancel(w) \/ Observe(w)
    \/ \E w \in Workers, ok \in BOOLEAN : Publish(w, ok)
    \/ Quiesce

Spec == Init /\ [][Next]_vars

Typed ==
    /\ rows \in [Workers -> [Inputs -> Facts \cup {"pending"}]]
    /\ phase \in [Workers -> {"running", "cancelled", "committed", "uncertain", "conflict"}]
    /\ saved \in Output \cup {Empty}
    /\ approval \subseteq Workers
    /\ deployments \in [Workers -> Deployments]

NoFalseReuse ==
    \A w \in approval : IF saved = Empty THEN FALSE ELSE saved.deployment = deployments[w]

CompletePublication ==
    IF saved = Empty THEN approval = {}
    ELSE \A i \in Inputs : /\ saved.rows[i] # "pending"
                              /\ saved.rows[i] = rows[saved.worker][i]

CancelNeverPublishes ==
    IF saved = Empty THEN TRUE ELSE phase[saved.worker] # "cancelled"

NoOverwrite == [][saved = Empty \/ saved' = saved]_vars

C2PA(stage, binding, chain) ==
    CASE stage = "missing" -> "not_found"
      [] stage = "blocked" -> "indeterminate"
      [] stage = "invalid" \/ binding = "mismatch" -> "invalid"
      [] binding = "unknown" -> "indeterminate"
      [] chain = "trusted" -> "verified"
      [] OTHER -> "untrusted"

VerificationSound ==
    \A b \in {"matched", "mismatch", "unknown"},
       c \in {"trusted", "unknown"},
       s \in {"missing", "blocked", "invalid", "valid"} :
        C2PA(s, b, c) = "verified" =>
            (s = "valid" /\ b = "matched" /\ c = "trusted")

=============================================================================
