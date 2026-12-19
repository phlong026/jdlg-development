package component

import (
	"encoding/binary"
	"hash/crc32"
	"testing"
)

func TestImageProviderNative4KChecksBothDimensionsAndPixelCount(t *testing.T) {
	header := agentDrawPNG(t, 44)[:33]
	for _, tc := range []struct {
		model, quality string
		w, h           uint32
		ok             bool
	}{
		{nanoBanana21, "uhd", 5504, 3072, true},
		{nanoBanana3, "4K", 3060, 5440, true},
		{nanoBanana3, "4K", 4096, 4096, true},
		{nanoBanana3, "4K", 4096, 1024, false},
		{nanoBanana21, "4K", 3200, 3200, false},
		{nanoBanana3, "hd", 2048, 2048, true},
		{sunburst26, "uhd", 2880, 2880, true},
	} {
		// DecodeConfig only reads the PNG IHDR chunk. Keep these routing
		// checks cheap without allocating seven large pixel buffers.
		binary.BigEndian.PutUint32(header[16:20], tc.w)
		binary.BigEndian.PutUint32(header[20:24], tc.h)
		binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))
		task := &AITaskContext{TaskType: "ai_draw", APIConfig: (&AITaskProcessor{}).imageConfigFor(tc.model, false), Payload: map[string]interface{}{"quality": tc.quality}}
		if err := validateNanoBanana4K(task, header); (err == nil) != tc.ok {
			t.Errorf("%s %s %dx%d: %v", tc.model, tc.quality, tc.w, tc.h, err)
		}
	}
}
