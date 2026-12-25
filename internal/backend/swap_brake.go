package backend

// The swap brake holds back jobs above the parallel limit while the Mac is
// swapping. It is judged over time, from the controller's host samples, because
// macOS keeps stale swap long after pressure ends, so the level of swap used
// says little about now. The floor never consults it.
const (
	brakeEngageSwapOut     = 1024 * 1024     // bytes/s in one sample
	brakeEngageSwapIn      = 4 * 1024 * 1024 // bytes/s in two consecutive samples
	brakeEngageGrowth      = 256 * 1024 * 1024
	brakeCalmSwapOut       = 256 * 1024 // bytes/s
	brakeCalmSwapIn        = 1024 * 1024
	brakeCalmGrowth        = 64 * 1024 * 1024
	brakeWindowSeconds     = 60.0 // the trailing window growth is measured over
	brakeCalmSeconds       = 30.0 // calm needed before release
	brakeMaxSampleGap      = resourceFreshSeconds
	brakeSwapInConsecutive = 2
)

const (
	brakeReasonObserving = "Observing swap activity before running jobs above the limit"
	brakeReasonCalm      = "Swap is calm"
)

// brakeReasonSwapping names the machine the way the platform does.
var brakeReasonSwapping = hostWords("Paused extra jobs: the Mac is swapping")

type swapSample struct {
	at, swapIn, swapOut, used float64
	// complete is false for the first sample after a restart, which has no rates.
	complete bool
	// skipped says the wall clock ran ahead of the steady one since the previous
	// sample, as it does across a sleep: the host was not observed meanwhile.
	skipped bool
}

// swapBrake is the brake's state machine. It starts engaged and has no clock of
// its own: every decision follows the timestamps of the samples it is given.
type swapBrake struct {
	engaged bool
	reason  string
	// started is the time of the first sample of the current history. A restart,
	// or a gap between samples, begins a new history.
	started, last float64
	seen          bool
	// calmSince starts the current unbroken run of calm samples, while calm is set.
	calmSince float64
	calm      bool
	highIn    int
	history   []swapSample
}

func newSwapBrake() *swapBrake {
	return &swapBrake{engaged: true, reason: brakeReasonObserving}
}

func (b *swapBrake) restart(at float64) {
	*b = swapBrake{engaged: true, reason: brakeReasonObserving, started: at, last: at, seen: true}
}

// observe takes the next host sample and updates the brake.
func (b *swapBrake) observe(s swapSample) {
	if !b.seen || s.skipped || s.at < b.last || s.at-b.last > brakeMaxSampleGap {
		// Missing history never reads as calm.
		b.restart(s.at)
	}
	// A sample's rates cover the interval since the one before it, so a calm run
	// begins there.
	previous := b.last
	b.last = s.at
	kept := b.history[:0]
	for _, h := range b.history {
		if h.at >= s.at-brakeWindowSeconds {
			kept = append(kept, h)
		}
	}
	b.history = append(kept, s)
	if !s.complete {
		b.calm, b.highIn = false, 0
		return
	}
	growth := s.used - b.history[0].used
	if s.swapIn > brakeEngageSwapIn {
		b.highIn++
	} else {
		b.highIn = 0
	}
	if s.swapOut > brakeEngageSwapOut || b.highIn >= brakeSwapInConsecutive || growth >= brakeEngageGrowth {
		b.engaged, b.reason, b.calm = true, brakeReasonSwapping, false
		return
	}
	if s.swapOut > brakeCalmSwapOut || s.swapIn > brakeCalmSwapIn || growth > brakeCalmGrowth {
		b.calm = false
		return
	}
	if !b.calm {
		b.calm, b.calmSince = true, previous
	}
	if b.engaged && s.at-b.calmSince >= brakeCalmSeconds && s.at-b.started >= brakeWindowSeconds {
		b.engaged, b.reason = false, brakeReasonCalm
	}
}
