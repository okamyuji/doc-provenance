package decision

// Classify 校正済みのC2PA検証結果から証憑の状態を得る。
func Classify(stage, binding, chain string) string {
	switch stage {
	case "missing":
		return "not_found"
	case "invalid":
		return "invalid"
	case "valid":
		return classifyBinding(binding, chain)
	default:
		return "indeterminate"
	}
}

func classifyBinding(binding, chain string) string {
	if binding == "mismatch" {
		return "invalid"
	}
	if binding != "matched" {
		return "indeterminate"
	}
	switch chain {
	case "trusted":
		return "verified"
	case "unknown":
		return "untrusted"
	default:
		return "indeterminate"
	}
}

// Reusable 要求、イメージ、信頼設定が一致した結果の再利用判定。
func Reusable(sameRequest, sameImage, sameTrust bool) bool {
	return sameRequest && sameImage && sameTrust
}
