package model

import (
	"math"
	"unicode/utf8"
)

// 与小程序 utils/buildingEstimate.ts 对齐。桩基础按图纸核算，框架结构固定 735 元/㎡。
var templateBudgetOptions = map[string]struct {
	group string
	rate  float64
}{
	"半地下室": {"地下室", 850}, "全地下室": {"地下室", 1700},
	"平屋顶": {"屋顶", 105}, "组合屋顶": {"屋顶", 145}, "坡屋顶": {"屋顶", 185},
	"燕尾脊":  {"屋顶", 202.61904761904759}, // JS 185 * (1.15 / 1.05) 的浮点结果
	"涂料外墙": {"外墙", 430}, "真石漆": {"外墙", 430}, "陶瓷砖外墙": {"外墙", 450},
	"石材外墙": {"外墙", 750}, "铝板/金属外立面": {"外墙", 750},
	"经济型": {"门窗", 530}, "标准型": {"门窗", 680}, "品质型": {"门窗", 1000},
}

type TemplateBudgetInput struct {
	FootprintArea  float64 `json:"footprintArea"`
	BuildingArea   float64 `json:"buildingArea"`
	FloorCount     int     `json:"floorCount"`
	FoundationType string  `json:"foundationType"`
	StructureType  string  `json:"structureType"`
	BasementType   string  `json:"basementType"`
	RoofType       string  `json:"roofType"`
	FacadeStyle    string  `json:"facadeStyle"`
	WindowStandard string  `json:"windowStandard"`
	Province       string  `json:"province,omitempty"`
	City           string  `json:"city,omitempty"`
}

func (m TemplateBudgetMaster) EstimateInput() TemplateBudgetInput {
	return TemplateBudgetInput{
		FootprintArea: m.FootprintArea, BuildingArea: m.BuildingArea, FloorCount: m.FloorCount,
		FoundationType: "桩基础", StructureType: "框架结构", BasementType: m.BasementType,
		RoofType: m.RoofType, FacadeStyle: m.FacadeStyle, WindowStandard: m.WindowStandard,
	}
}

func (in TemplateBudgetInput) Validate() error {
	if !validBudgetNumber(in.FootprintArea, 100000) || !validBudgetNumber(in.BuildingArea, 100000) || in.BuildingArea < in.FootprintArea || in.FloorCount < 1 || in.FloorCount > 20 {
		return ErrInvalidTemplateBudget
	}
	if in.FoundationType != "桩基础" || in.StructureType != "框架结构" ||
		(in.BasementType != "无地下室" && templateBudgetOptions[in.BasementType].group != "地下室") ||
		templateBudgetOptions[in.RoofType].group != "屋顶" || templateBudgetOptions[in.FacadeStyle].group != "外墙" ||
		templateBudgetOptions[in.WindowStandard].group != "门窗" ||
		utf8.RuneCountInString(in.Province) > 40 || utf8.RuneCountInString(in.City) > 40 {
		return ErrInvalidTemplateBudget
	}
	return nil
}

// Estimate 按分项先取整到元，再按 94.5% 取整到分，最终单位为元。精装图册价不参与计算。
func (in TemplateBudgetInput) Estimate(rates map[string]float64) float64 {
	price := func(key string) float64 {
		base := templateBudgetOptions[key].rate
		if override := rates[key]; base > 0 && override > 0 {
			return override
		}
		return base
	}
	a := in.BuildingArea
	items := []float64{
		a * 735, a * price(in.RoofType), a * .25 * price(in.WindowStandard), a * price(in.FacadeStyle), a * 100,
		in.FootprintArea * price(in.BasementType),
	}
	var cents float64
	for _, item := range items {
		cents += math.Round(math.Round(item) * 94.5)
	}
	return cents / 100
}
