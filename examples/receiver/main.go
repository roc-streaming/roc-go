package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/ebitengine/oto/v3"
	"github.com/roc-streaming/roc-go/roc"
)

func main() {
	// Command-line options.
	host := flag.String("host", "0.0.0.0", "local address to bind")
	sourcePort := flag.Int("source-port", 10001, "local source (audio) port")
	repairPort := flag.Int("repair-port", 10002, "local repair (FEC) port")
	controlPort := flag.Int("control-port", 10003, "local control (RTCP) port")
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

	// Create receiver.
	// Receiver gets packets from the network and produces audio samples.
	receiver, err := roc.OpenReceiver(context, roc.ReceiverConfig{
		// Frames produced by receiver will have this format.
		FrameEncoding: roc.MediaEncoding{
			Rate:     uint32(*rate),
			Format:   roc.FormatPcmFloat32,
			Channels: roc.ChannelLayoutStereo,
		},
		// Receiver clock is driven by ReadFloats calls.
		ClockSource: roc.ClockSourceInternal,
	})
	if err != nil {
		log.Fatalf("open receiver: %v", err)
	}
	defer func() {
		if err := receiver.Close(); err != nil {
			log.Fatalf("close receiver: %v", err)
		}
	}()

	// Build endpoint URIs.
	// Audio source and repair packets go to different ports.
	// Control packets (RTCP) are used for feedback.
	sourceURI := fmt.Sprintf("rtp+rs8m://%s:%d", *host, *sourcePort)
	repairURI := fmt.Sprintf("rs8m://%s:%d", *host, *repairPort)
	controlURI := fmt.Sprintf("rtcp://%s:%d", *host, *controlPort)

	// Bind receiver to local endpoints.
	if err := bindEndpoint(receiver, roc.InterfaceAudioSource, sourceURI); err != nil {
		log.Fatalf("bind source endpoint: %v", err)
	}
	if err := bindEndpoint(receiver, roc.InterfaceAudioRepair, repairURI); err != nil {
		log.Fatalf("bind repair endpoint: %v", err)
	}
	if err := bindEndpoint(receiver, roc.InterfaceAudioControl, controlURI); err != nil {
		log.Fatalf("bind control endpoint: %v", err)
	}

	log.Printf("listening on %s (%d/%d/%d)", *host, *sourcePort, *repairPort, *controlPort)
	log.Printf("press Ctrl+C to stop")

	// Set up speaker output using oto.
	otoCtx, ready, err := oto.NewContext(&oto.NewContextOptions{
		SampleRate:   *rate,
		ChannelCount: 2,
		Format:       oto.FormatFloat32LE,
	})
	if err != nil {
		log.Fatalf("open audio output: %v", err)
	}
	<-ready

	// reader pulls samples from Roc and converts them to bytes for oto.
	player := otoCtx.NewPlayer(&rocReader{receiver: receiver, channels: 2, frameSamples: 320})
	player.Play()

	// Stop on SIGINT/SIGTERM.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	log.Printf("stopping receiver")
	// Pause playback before exit.
	player.Pause()
}

// rocReader reads float32 samples from a Roc receiver and provides them as bytes.
type rocReader struct {
	receiver     *roc.Receiver
	channels     int
	frameSamples int

	mu  sync.Mutex
	buf []byte
	off int
}

func (r *rocReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	total := 0
	for total < len(p) {
		// Refill buffer when empty.
		if r.off >= len(r.buf) {
			samples := make([]float32, r.frameSamples)
			if err := r.receiver.ReadFloats(samples); err != nil {
				return total, fmt.Errorf("read samples: %w", err)
			}

			r.buf = make([]byte, len(samples)*4)
			for i, sample := range samples {
				binary.LittleEndian.PutUint32(r.buf[i*4:], math.Float32bits(sample))
			}
			r.off = 0
		}

		n := copy(p[total:], r.buf[r.off:])
		r.off += n
		total += n
	}

	return total, nil
}

func bindEndpoint(receiver *roc.Receiver, iface roc.Interface, uri string) error {
	endpoint, err := roc.ParseEndpoint(uri)
	if err != nil {
		return fmt.Errorf("parse endpoint %q: %w", uri, err)
	}
	if err := receiver.Bind(roc.SlotDefault, iface, endpoint); err != nil {
		return fmt.Errorf("bind %q: %w", uri, err)
	}
	return nil
}
