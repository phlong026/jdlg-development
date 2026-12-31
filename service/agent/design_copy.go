package agent

import (
	"regexp"
	"strings"
)

// Match explicit file and page citations at a clause boundary. The origin of
// a design idea or a mention of a window position is part of the prose.
const (
	bookNumber    = `[0-9０-９零〇一二三四五六七八九十百两N]+`
	bookPage      = `第[ 　]*` + bookNumber + `(?:[ 　、，,至到和及~～—-]+` + bookNumber + `)*[ 　]*页`
	bookFloor     = `((?:地下)?` + bookNumber + `[ 　]*[层楼])`
	bookExtension = `\.(?:pdf|docx?|xlsx?|pptx?|dwg|dxf|png|jpe?g|webp)`
	bookFile      = `(?:《[^》\r\n]+|[^。；;，,！？\r\n]*?)` + bookExtension + `[》”」】"']?`
	bookPlanTitle = `《[^》\r\n]*(?:户型图|平面图|施工图|图纸|图册|图集|方案|设计稿|文件|文档|` + bookExtension + `)[^》\r\n]*》`
	bookTitle     = `《[^》\r\n]+》`
	bookDrawing   = `[^。；;，,！？\r\n]*?(?:户型图|平面图|图纸|文件|文档)[》”」】"']?`
	bookUpload    = `(?:(?:业主|用户|您)?(?:上传|提供)的?[ 　]*)?(?:CAD|PDF|原始|原有)?[ 　]*(?:` + bookNumber + `[ 　]*[层楼][ 　]*)?(?:住宅|别墅|建筑)?(?:户型图|平面图|图纸|文件|文档)`
	bookOrigin    = `(?:(?:本案|本项目|本设计|本次设计|本方案)?(?:取自|来自|源自)|(?:图纸来源|资料来源|来源)[：:])`
	bookSource    = `(?:` + bookOrigin + `|(?:本案|本项目|本设计|本次设计|本方案|平面)?(?:依据|根据|基于|参考|参照|沿用|摘自|按)|设计依据[：:])`
	bookReference = `(?:` + bookSource + `[ 　]*(?:` + bookFile + `|` + bookUpload + `)|` +
		bookOrigin + `[ 　]*(?:` + bookTitle + `|` + bookDrawing + `))(?:[ 　]*` + bookPage + `)?` +
		`|(?:` + bookSource + `[ 　]*)?` + bookPlanTitle + `[ 　]*` + bookPage
	bookSelection = bookFloor + `(?:选用|采用|按|使用|选取)` + bookPage + `的?方案`
)

var (
	bookSentence = regexp.MustCompile(`[^。！？\r\n]+[。！？]?`)
	bookCitation = regexp.MustCompile(`(?i)^[ \t　]*(?:` + bookReference + `)(?:展开|所示)?[ 　]*(?:[，,。；;：:.]|$)[ 　]*`)
	// With no punctuation after a page number the text is part of a
	// sentence. Remove only the reference, leaving the verb and layout.
	bookInlinePage = regexp.MustCompile(`(?i)` + bookPlanTitle + `[ 　]*` + bookPage + `[ 　]*`)
	bookFileField  = regexp.MustCompile(`^[ \t　]*(?:来源文件|文件来源|原始文件|上传文件|源文件|文件名)[ 　]*[：:][^，,；;。！？\r\n]+。?$`)
	bookRoomUse    = regexp.MustCompile(`^(?:该处|此处)?房名(?:文字)?无法核实[，,]按(?:本册)?清单作([^，,。；;！？\r\n]{1,16})设计。$`)
	bookAside      = regexp.MustCompile(`(?i)[(（【][ 　]*(?:` + bookReference + `)[ 　]*[)）】]`)
	bookStyleRef   = regexp.MustCompile(`(?i)^(彩平|效果图)仅?参考` + bookFile + `的表现方式[，,]`)
	bookChoiceLead = regexp.MustCompile(`^` + bookSelection + `[，,][ 　]*`)
	bookChoiceText = regexp.MustCompile(`^` + bookFloor + `(?:采用|选用)([^，,；;]+)的` + bookPage + `方案(。?)$`)
	bookSourceEnd  = regexp.MustCompile(`(?i)(?:^|[，,；;])(?:` +
		`(?:` + bookReference + `)(?:[，,]依次对应` + bookNumber + `至` + bookNumber + `层)?|` +
		bookSelection + `|不采用` + bookPage + `方案|` +
		bookPage + `(?:是|为|属于)备选(?:方案)?(?:[，,](?:未|不)(?:编入|纳入|收入)本册)?)(?:。)?$`)
)

func bookletProse(kind, text string) string {
	if kind != "design_note" && kind != "concept" && kind != "room_note" {
		return text
	}
	var result strings.Builder
	for line := range strings.Lines(text) {
		edited := bookSentence.ReplaceAllStringFunc(line, func(sentence string) string {
			if bookFileField.MatchString(sentence) {
				return ""
			}
			if strings.ContainsAny(sentence, "(（【") {
				sentence = bookAside.ReplaceAllString(sentence, "")
				if strings.Trim(sentence, " \t　。！？.，,；;") == "" {
					return ""
				}
			}
			if m := bookSourceEnd.FindStringIndex(sentence); m != nil {
				if m[0] == 0 {
					return ""
				}
				end := ""
				if strings.HasSuffix(sentence, "。") {
					end = "。"
				}
				sentence = sentence[:m[0]] + end
			}
			sentence = bookCitation.ReplaceAllString(sentence, "")
			sentence = bookStyleRef.ReplaceAllString(sentence, "$1")
			if strings.Contains(sentence, "页") {
				sentence = bookInlinePage.ReplaceAllString(sentence, "")
				sentence = bookChoiceLead.ReplaceAllString(sentence, "$1")
				sentence = bookChoiceText.ReplaceAllString(sentence, "$1$2$3")
			}
			if kind == "room_note" && strings.Contains(sentence, "房名") {
				// Keep uncertain uses provisional without narrating the scan.
				sentence = bookRoomUse.ReplaceAllString(sentence, "此处先按${1}设计，实际功能待核实。")
			}
			return sentence
		})
		if line == edited || strings.TrimSpace(edited) != "" {
			result.WriteString(edited)
		}
	}
	if result.String() == text {
		return text
	}
	return strings.TrimSpace(result.String())
}
