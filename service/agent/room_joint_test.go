package agent

import (
	"service/agent/whitebox"
	"testing"
)

func TestJointShotsNeedConnectedLandmarks(t *testing.T) {
	v := []whitebox.JointShot{{Landmarks: []int{1, 4}}, {Landmarks: []int{2}}, {Landmarks: []int{4, 3}}}
	if linkedViews(v) {
		t.Fatal("isolated shot")
	}
	v[2].Landmarks = append(v[2].Landmarks, 2)
	if !linkedViews(v) {
		t.Fatal("indirect connection lost")
	}
}
