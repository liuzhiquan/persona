package extterminal

type frame struct {
	Seq  int    `json:"seq"`
	Full bool   `json:"full"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	Data string `json:"data"`
}

type framePush struct {
	Cols      int    `json:"cols"`
	Data      string `json:"data"`
	Epoch     string `json:"epoch"`
	Full      bool   `json:"full"`
	MachineID string `json:"machine_id"`
	Rows      int    `json:"rows"`
	Seq       int    `json:"seq"`
	SessionID string `json:"session_id"`
	Type      string `json:"type"`
}

// Frame names the unexported frame shape for callers and tests.
type Frame = frame

// FramePush names the unexported outgoing-message shape.
type FramePush = framePush

// FrameMessage stamps a frame with the machine, session and stream epoch it belongs to.
func FrameMessage(machineID, sessionID, epoch string, f Frame) FramePush {
	return framePush{Type: "terminal", MachineID: machineID, SessionID: sessionID, Epoch: epoch,
		Seq: f.Seq, Full: f.Full, Cols: f.Cols, Rows: f.Rows, Data: f.Data}
}

// ReplayFrames returns the frames after after when the subscriber is on the current epoch and the cache still reaches
// that sequence; otherwise it returns the retained frames from the whole one.
func ReplayFrames(currentEpoch, epoch string, after int, frames []Frame) []Frame {
	if len(frames) == 0 {
		return nil
	}
	if epoch == currentEpoch && after >= frames[0].Seq {
		for i, f := range frames {
			if f.Seq > after {
				return frames[i:]
			}
		}
		return nil
	}
	return frames
}
