package prompts

// CardWakeRetry asks the receiving conversation to handle a card after its
// original turn ended without action.
type CardWakeRetry struct {
	Language    string
	Original    string
	OwnerAnswer bool
	TodoID      string
}

func RenderCardWakeRetry(a CardWakeRetry) string { return render("assistant/card_wake_retry", a) }
