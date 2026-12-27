package colabmodel

import "bytes"

// StreamCut binds a checkpoint and tail to a namespace. Chain resolution belongs to the caller.
type StreamCut struct {
	StreamID       string
	Namespace      string
	CheckpointHash *[32]byte
	CheckpointSeq  string
	TailHeadSeq    string
	TailHeadHash   [32]byte
}

func (cut StreamCut) Encode() ([]byte, error) {
	checkpoint, cpErr := parseDecimal(cut.CheckpointSeq, true)
	tail, tailErr := parseDecimal(cut.TailHeadSeq, true)
	if !ValidGeneratedID(cut.StreamID) || !validNamespace(cut.Namespace) ||
		cpErr != nil || tailErr != nil || checkpoint > tail ||
		(checkpoint == 0) != (cut.CheckpointHash == nil) ||
		tail == 0 && cut.TailHeadHash != [32]byte{} {
		return nil, ErrInvalid
	}
	var hash []byte
	if cut.CheckpointHash != nil {
		hash = cut.CheckpointHash[:]
	}
	return frame([]byte("tmt-colab-stream-cut-v1"), []byte("1"), []byte(cut.StreamID),
		[]byte(cut.Namespace), hash, []byte(cut.CheckpointSeq), []byte(cut.TailHeadSeq), cut.TailHeadHash[:])
}

func DecodeStreamCut(input []byte) (StreamCut, error) {
	fields, err := splitFields(input, 8, 1024)
	if err != nil || string(fields[0]) != "tmt-colab-stream-cut-v1" || string(fields[1]) != "1" ||
		len(fields[7]) != 32 || len(fields[4]) != 0 && len(fields[4]) != 32 {
		return StreamCut{}, ErrInvalid
	}
	cut := StreamCut{
		StreamID: string(fields[2]), Namespace: string(fields[3]),
		CheckpointSeq: string(fields[5]), TailHeadSeq: string(fields[6]),
		TailHeadHash: [32]byte(fields[7]),
	}
	if len(fields[4]) == 32 {
		hash := [32]byte(fields[4])
		cut.CheckpointHash = &hash
	}
	canonical, err := cut.Encode()
	if err != nil || !bytes.Equal(canonical, input) {
		return StreamCut{}, ErrInvalid
	}
	return cut, nil
}
