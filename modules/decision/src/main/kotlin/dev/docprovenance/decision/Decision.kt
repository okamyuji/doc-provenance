package dev.docprovenance.decision

fun classify(
    stage: String,
    binding: String,
    chain: String,
): String =
    when (stage) {
        "missing" -> "not_found"
        "invalid" -> "invalid"
        "valid" -> classifyBinding(binding, chain)
        else -> "indeterminate"
    }

private fun classifyBinding(
    binding: String,
    chain: String,
): String =
    when (binding) {
        "mismatch" -> "invalid"
        "matched" -> classifyChain(chain)
        else -> "indeterminate"
    }

private fun classifyChain(chain: String): String =
    when (chain) {
        "trusted" -> "verified"
        "unknown" -> "untrusted"
        else -> "indeterminate"
    }

fun reusable(
    sameRequest: Boolean,
    sameImage: Boolean,
    sameTrust: Boolean,
): Boolean = sameRequest && sameImage && sameTrust
