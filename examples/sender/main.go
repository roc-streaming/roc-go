package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/roc-streaming/roc-go/roc"
)

func main() {
	// Command-line options.
	host := flag.String("host", "127.0.0.1", "receiver host name or IP address")
	sourcePort := flag.Int("source-port", 10001, "receiver source (audio) port")
	repairPort := flag.Int("repair-port", 10002, "receiver repair (FEC) port")
	controlPort := flag.Int("control-port", 10003, "receiver control (RTCP) port")
	rate := flag.Int("rate", 44100, "sample rate")
	flag.Parse()

	// Create context.
	// Context holds shared resources like the network worker thread and clock.
	context, err := roc.OpenContext(roc.ContextConfig{})
	if err != nil {
		log.Fatalf("open context: %v", err)
	}
	defer func() {
		if err := context.Close(); err != nil {
			log.Fatalf("close context: %v", err)
		}
	}()

	// Create sender.
	// Sender gets samples from the app and sends them to the remote receiver.
	sender, err := roc.OpenSender(context, roc.SenderConfig{
		// Frames passed to sender will have this format.
		FrameEncoding: roc.MediaEncoding{
			Rate:     uint32(*rate),
			Format:   roc.FormatPcmFloat32,
			Channels: roc.ChannelLayoutStereo,
		},
		// Packets sent over network will use this format.
		PacketEncoding: roc.PacketEncodingAvpL16Stereo,
		// Enable forward error correction (FEC).
		FecEncoding: roc.FecEncodingRs8m,
		// Sender clock is driven by WriteFloats calls.
		ClockSource: roc.ClockSourceInternal,
	})
	if err != nil {
		log.Fatalf("open sender: %v", err)
	}
	defer func() {
		if err := sender.Close(); err != nil {
			log.Fatalf("close sender: %v", err)
		}
	}()

	// Build endpoint URIs.
	// Audio source and repair packets go to different ports.
	// Control packets (RTCP) are used for feedback.
	sourceURI := fmt.Sprintf("rtp+rs8m://%s:%d", *host, *sourcePort)
	repairURI := fmt.Sprintf("rs8m://%s:%d", *host, *repairPort)
	controlURI := fmt.Sprintf("rtcp://%s:%d", *host, *controlPort)

	// Connect sender to receiver endpoints.
	if err := connectEndpoint(sender, roc.InterfaceAudioSource, sourceURI); err != nil {
		log.Fatalf("connect source endpoint: %v", err)
	}
	if err := connectEndpoint(sender, roc.InterfaceAudioRepair, repairURI); err != nil {
		log.Fatalf("connect repair endpoint: %v", err)
	}
	if err := connectEndpoint(sender, roc.InterfaceAudioControl, controlURI); err != nil {
		log.Fatalf("connect control endpoint: %v", err)
	}

	log.Printf("sending stereo sine wave to %s (%d/%d/%d)", *host, *sourcePort, *repairPort, *controlPort)
	log.Printf("press Ctrl+C to stop")

	// Stop on SIGINT/SIGTERM.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	// Generate and send a 440 Hz stereo sine wave.
	const (
		frequency    = 440.0
		frameSamples = 320 // number of float32 samples per frame (interleaved stereo)
	)

	samples := make([]float32, frameSamples)
	channels := 2
	sampleIndex := 0

	// Pace writes so we generate samples in near real time.
	ticker := time.NewTicker(time.Duration(frameSamples/channels) * time.Second / time.Duration(*rate))
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			log.Printf("stopping sender")
			return
		case <-ticker.C:
			for i := 0; i < len(samples); i += channels {
				t := float64(sampleIndex) / float64(*rate)
				value := float32(math.Sin(2 * math.Pi * frequency * t))
				// Left and right channels get the same value.
				samples[i] = value
				samples[i+1] = value
				sampleIndex++
			}

			// Write samples to sender.
			// The call blocks until samples are accepted.
			if err := sender.WriteFloats(samples); err != nil {
				log.Fatalf("write samples: %v", err)
			}
		}
	}
}

func connectEndpoint(sender *roc.Sender, iface roc.Interface, uri string) error {
	endpoint, err := roc.ParseEndpoint(uri)
	if err != nil {
		return fmt.Errorf("parse endpoint %q: %w", uri, err)
	}
	if err := sender.Connect(roc.SlotDefault, iface, endpoint); err != nil {
		return fmt.Errorf("connect %q: %w", uri, err)
	}
	return nil
}
