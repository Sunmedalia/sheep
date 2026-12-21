package terminal

import (
	"image/color"
	"testing"
)

func TestFeedSeqBumpsOnMutationsAndDefaultColors(t *testing.T) {
	s, err := StartBackendWithOptions(newStubPTYBackend(), StartOptions{Width: 40, Height: 12})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s0 := s.CurrentFeedSeq()

	s.Feed([]byte("hello world\r\n"))
	s1 := s.CurrentFeedSeq()
	if s1 <= s0 {
		t.Fatalf("expected Feed to bump FeedSeq: before=%d after=%d", s0, s1)
	}

	s.Resize(50, 14)
	s2 := s.CurrentFeedSeq()
	if s2 <= s1 {
		t.Fatalf("expected Resize to bump FeedSeq: before=%d after=%d", s1, s2)
	}

	s.SetThemeColors(color.RGBA{R: 0xee, G: 0xee, B: 0xee, A: 0xff}, color.RGBA{R: 0x11, G: 0x11, B: 0x11, A: 0xff}, nil, false)
	s3 := s.CurrentFeedSeq()
	if s3 <= s2 {
		t.Fatalf("expected SetThemeColors to bump FeedSeq: before=%d after=%d", s2, s3)
	}

	s.ClearScrollback()
	s4 := s.CurrentFeedSeq()
	if s4 <= s3 {
		t.Fatalf("expected ClearScrollback to bump FeedSeq: before=%d after=%d", s3, s4)
	}
}
