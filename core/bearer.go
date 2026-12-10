package core

// Bearer is the kind of physical network a session is running over. The transport
// is identical across bearers, but a few tuning choices differ: cellular links
// pair a high, variable base RTT with deep carrier buffers, so they want tighter
// local backpressure and more delay tolerance before the congestion controller
// mistakes baseline latency for queue growth. The platform reports the bearer and
// re-reports it on handover; absent any report the session behaves as it always
// did (unknown == the previous, bearer-agnostic defaults).
type Bearer int32

const (
	BearerUnknown Bearer = iota
	BearerWiFi
	BearerCellular
)

// SetBearer records the physical network kind from a string the platform supplies
// ("cellular", "wifi"/"wi-fi", anything else -> unknown). Safe for concurrent use.
func (c *Client) SetBearer(kind string) {
	c.networkKind.Store(int32(parseBearer(kind)))
}

func parseBearer(kind string) Bearer {
	switch kind {
	case "cellular", "mobile", "wwan", "cell":
		return BearerCellular
	case "wifi", "wi-fi", "wlan", "ethernet", "wired":
		return BearerWiFi
	default:
		return BearerUnknown
	}
}

func (c *Client) bearer() Bearer { return Bearer(c.networkKind.Load()) }

// onCellular reports whether the session is known to be on a cellular bearer.
// Unknown is treated as not-cellular so a platform that never reports keeps the
// conservative, bearer-agnostic behavior rather than guessing.
func (c *Client) onCellular() bool { return c.bearer() == BearerCellular }
