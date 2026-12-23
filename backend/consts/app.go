package consts

type CopySetting string

const (
	CopySettingNone     CopySetting = ""         // 无限制
	CopySettingAppend   CopySetting = "append"   // 增加内容尾巴
	CopySettingDisabled CopySetting = "disabled" // 禁止复制内容
)

// Valid: one of the three values above.
func (s CopySetting) Valid() bool {
	switch s {
	case CopySettingNone, CopySettingAppend, CopySettingDisabled:
		return true
	}
	return false
}

type WatermarkSetting string

const (
	WatermarkDisabled WatermarkSetting = ""        // 未开启水印
	WatermarkHidden   WatermarkSetting = "hidden"  // 隐形水印
	WatermarkVisible  WatermarkSetting = "visible" // 显性水印
)

// Valid: one of the three values above. The app shows a watermark only for
// hidden and visible; anything else is no watermark.
func (s WatermarkSetting) Valid() bool {
	switch s {
	case WatermarkDisabled, WatermarkHidden, WatermarkVisible:
		return true
	}
	return false
}

type HomePageSetting string

const (
	HomePageSettingDoc    HomePageSetting = "doc"    // 文档页面
	HomePageSettingCustom HomePageSetting = "custom" // 自定义首页
)
