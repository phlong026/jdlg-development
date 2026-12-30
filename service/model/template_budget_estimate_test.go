package model

import (
	"errors"
	"strings"
	"testing"
)

// 与小程序 aicost-template-budget.test.js 共用的验收样例。
func TestTemplateBudgetEstimate(t *testing.T) {
	master := TemplateBudgetMaster{ID: "j02", Name: "新中式", FootprintArea: 142, BuildingArea: 380, FloorCount: 3, BasementType: "全地下室", RoofType: "坡屋顶", FacadeStyle: "真石漆", WindowStandard: "标准型"}
	input := master.EstimateInput()
	if err := input.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := input.Estimate(nil); got != 809865 {
		t.Fatalf("reference %v", got)
	}
	rates := map[string]float64{"全地下室": 1800, "坡屋顶": 200, "真石漆": 435, "标准型": 700, "桩基础": 123, "框架结构": 1000}
	if got := input.Estimate(rates); got != 809865+(14200+380*25)*.945 {
		t.Fatalf("rate override %v", got)
	}
	input.FootprintArea = 150
	input.BuildingArea = 400
	input.WindowStandard = "品质型"
	if got := input.Estimate(nil); got != 883575 {
		t.Fatalf("custom %v", got)
	}
	for name, change := range map[string]func(*TemplateBudgetInput){
		"pile":             func(i *TemplateBudgetInput) { i.FoundationType = "独立基础" },
		"frame":            func(i *TemplateBudgetInput) { i.StructureType = "钢结构" },
		"unsupported wall": func(i *TemplateBudgetInput) { i.FacadeStyle = "木材" },
		"empty floor":      func(i *TemplateBudgetInput) { i.FloorCount = 0 },
		"too much land":    func(i *TemplateBudgetInput) { i.FootprintArea = 450 },
		"bad precision":    func(i *TemplateBudgetInput) { i.BuildingArea = 400.123 },
		"long location":    func(i *TemplateBudgetInput) { i.Province = strings.Repeat("省", 41) },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := input
			change(&invalid)
			if err := invalid.Validate(); !errors.Is(err, ErrInvalidTemplateBudget) {
				t.Fatalf("invalid adjustment accepted: %v", err)
			}
		})
	}
}
