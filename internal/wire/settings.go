package wire

// Settings is what `agent-heavy settings get` prints: the operator's admission
// headroom, in percent. The keys are the setting names `settings set` accepts.
// HeadroomRange is the whole percents a headroom accepts.
type Settings struct {
	HeadroomCPU    int           `json:"headroom.cpu"`
	HeadroomMemory int           `json:"headroom.memory"`
	HeadroomRange  HeadroomRange `json:"headroomRange"`
}
