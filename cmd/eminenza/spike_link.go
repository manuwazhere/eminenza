//go:build spikelink

package main

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"
)

// Linked only with -tags spikelink, to measure what the engine costs.
func init() {
	if len(spikeLinkSink) > 0 {
		cfg := torrent.NewDefaultClientConfig()
		cfg.DefaultStorage = storage.NewFile(spikeLinkSink)
		c, _ := torrent.NewClient(cfg)
		_, _ = c.AddMagnet(spikeLinkSink)
		c.Close()
	}
}

var spikeLinkSink string
