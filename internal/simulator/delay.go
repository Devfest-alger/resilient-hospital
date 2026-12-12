package simulator

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var safeDevice = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,31}$`)

// DelayHospitals delays outgoing packets for this pair only. Zero removes delay.
// Other traffic uses the final priority band. All names and addresses are read
// from the demo topology, never from an API-supplied command word.
func (c *Controller) DelayHospitals(ctx context.Context, a, b string, milliseconds int) error {
	ha, hb, err := c.pair(a, b)
	if err != nil {
		return err
	}
	if milliseconds < 0 || milliseconds > 10000 {
		return fmt.Errorf("delay: milliseconds from 0 to 10000: %w", ErrBadRequest)
	}
	return c.act(ctx, "delay", ha.Name+"-"+hb.Name, strconv.Itoa(milliseconds)+"ms", func(ctx context.Context) error {
		for _, side := range [][2]*Hospital{{ha, hb}, {hb, ha}} {
			if err := c.delay(ctx, side[0], side[1], milliseconds); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *Controller) delay(ctx context.Context, h, peer *Hospital, milliseconds int) error {
	if c.delayDevices == nil {
		c.delayDevices = map[string]string{}
	}
	device := c.delayDevices[h.Name]
	if device == "" {
		if milliseconds == 0 {
			return nil
		}
		out, err := c.podman(ctx, "exec", h.Nebula, "ip", "-j", "route", "get", peer.Underlay.String())
		if err != nil {
			return err
		}
		var routes []struct {
			Dev string `json:"dev"`
		}
		if err := json.Unmarshal(out.Stdout, &routes); err != nil {
			return err
		}
		if len(routes) != 1 || !safeDevice.MatchString(routes[0].Dev) {
			return fmt.Errorf("invalid route device")
		}
		device = routes[0].Dev
		bands := len(c.Topo.Hospitals) + 1
		if bands > 16 {
			return fmt.Errorf("delay supports at most 15 hospitals")
		}
		args := []string{"qdisc", "add", "dev", device, "root", "handle", "120:", "prio", "bands", strconv.Itoa(bands), "priomap"}
		args = append(args, strings.Fields(strings.Repeat(strconv.Itoa(bands-1)+" ", 16))...)
		if _, err := c.podman(ctx, append([]string{"exec", h.Nebula, "tc"}, args...)...); err != nil {
			return err
		}
		c.delayDevices[h.Name] = device
	}
	band := strconv.Itoa(slices.Index(c.Topo.Names(), peer.Name) + 1)
	_, err := c.podman(ctx, "exec", h.Nebula, "tc", "qdisc", "replace", "dev", device, "parent", "120:"+band, "handle", band+":", "netem", "delay", strconv.Itoa(milliseconds)+"ms")
	if err != nil {
		return err
	}
	_, err = c.podman(ctx, "exec", h.Nebula, "tc", "filter", "replace", "dev", device, "parent", "120:", "protocol", "ip", "pref", band, "u32", "match", "ip", "dst", peer.Underlay.String()+"/32", "flowid", "120:"+band)
	return err
}
