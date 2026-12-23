package transcript

// AutoResumeClientIDPrefix marks the ordinary "continue" message the one-shot
// restart recovery sends into the conversation. It is not an owner delivery:
// the transcript assessment treats it as the fenced continuation, and channel
// watchers re-point their run at this id so the answer returns to the original
// topic.
const AutoResumeClientIDPrefix = "turn-resume:"
