package vault

import (
	"slices"
	"strings"
)

// localizedText keeps the three supported UI languages together. Empty ja
// falls back to English for text that has not been translated.
type localizedText struct {
	zhHans string
	en     string
	ja     string
}

func (text localizedText) value(locale string) string {
	switch catalogLanguage(locale) {
	case "zh-Hans":
		return text.zhHans
	case "ja":
		if text.ja != "" {
			return text.ja
		}
	}
	return text.en
}

type localizedOptions struct {
	zhHans []string
	en     []string
	ja     []string
}

func (options localizedOptions) values(locale string) []string {
	var values []string
	switch catalogLanguage(locale) {
	case "zh-Hans":
		values = options.zhHans
	case "ja":
		if len(options.ja) > 0 {
			values = options.ja
		} else {
			values = options.en
		}
	default:
		values = options.en
	}
	return slices.Clone(values)
}

func catalogLanguage(locale string) string {
	switch {
	case strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh"):
		return "zh-Hans"
	case strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "ja"):
		return "ja"
	default:
		return "en"
	}
}

type fieldCatalogEntry struct {
	options     localizedOptions
	placeholder localizedText
}

var bankOptions = localizedOptions{
	zhHans: []string{
		"中国工商银行", "中国建设银行", "中国农业银行", "中国银行", "招商银行", "交通银行",
		"中国邮政储蓄银行", "中信银行", "浦发银行", "兴业银行", "中国民生银行", "中国光大银行",
		"平安银行", "广发银行", "华夏银行", "微众银行", "网商银行", "汇丰银行 (HSBC)",
		"渣打银行", "花旗银行 (Citibank)", "摩根大通 (Chase)", "中银香港 (BOCHK)",
	},
	en: []string{
		"Industrial and Commercial Bank of China (ICBC)", "China Construction Bank (CCB)",
		"Agricultural Bank of China (ABC)", "Bank of China (BOC)", "China Merchants Bank (CMB)",
		"Bank of Communications (BOCOM)", "Postal Savings Bank of China (PSBC)", "China CITIC Bank",
		"Shanghai Pudong Development Bank (SPDB)", "Industrial Bank (CIB)", "China Minsheng Bank (CMBC)",
		"China Everbright Bank (CEB)", "Ping An Bank", "China Guangfa Bank (CGB)", "Hua Xia Bank",
		"WeBank", "MYbank", "HSBC", "Standard Chartered", "Citibank", "JPMorgan Chase",
		"Bank of China (Hong Kong) (BOCHK)",
	},
	ja: []string{
		"中国工商銀行 (ICBC)", "中国建設銀行 (CCB)", "中国農業銀行 (ABC)", "中国銀行 (BOC)",
		"招商銀行 (CMB)", "交通銀行 (BOCOM)", "中国郵政貯蓄銀行 (PSBC)", "中信銀行 (CITIC)",
		"上海浦東発展銀行 (SPDB)", "興業銀行 (CIB)", "中国民生銀行 (CMBC)", "中国光大銀行 (CEB)",
		"平安銀行", "広発銀行 (CGB)", "華夏銀行 (HXB)", "微衆銀行 (WeBank)", "網商銀行 (MYbank)",
		"HSBC", "スタンダードチャータード銀行", "シティバンク (Citibank)", "JPMorgan Chase",
		"中銀香港 (BOCHK)",
	},
}

var relationOptions = localizedOptions{
	zhHans: []string{"配偶", "父亲", "母亲", "子女", "兄弟姐妹", "伴侣", "朋友", "同事", "房东", "医生"},
	en:     []string{"Spouse", "Father", "Mother", "Child", "Sibling", "Partner", "Friend", "Colleague", "Landlord", "Doctor"},
	ja:     []string{"配偶者", "父", "母", "子", "兄弟姉妹", "パートナー", "友人", "同僚", "大家", "医師"},
}

var insurerOptions = localizedOptions{
	zhHans: []string{"中国平安", "中国人保 PICC", "太平洋保险", "中国人寿", "泰康保险", "众安保险", "友邦 AIA", "阳光保险", "大地保险", "新华保险"},
	en: []string{
		"Ping An Insurance", "PICC", "China Pacific Insurance (CPIC)", "China Life Insurance",
		"Taikang Insurance", "ZhongAn Insurance", "AIA", "Sunshine Insurance", "China Dadi Insurance",
		"New China Life Insurance",
	},
	ja: []string{
		"中国平安保険", "PICC（中国人民保険）", "太平洋保険 (CPIC)", "中国人寿保険", "泰康保険",
		"衆安保険", "AIA", "陽光保険", "大地保険", "新華保険",
	},
}

var relationPlaceholder = localizedText{
	zhHans: "例如：配偶 / 父母 / 同事",
	en:     "e.g. Spouse / Parent / Colleague",
	ja:     "例：配偶者 / 父 / 同僚",
}

// fieldCatalog is the single source for built-in preset options and input
// hints. FieldSpec.Options stays the Chinese list for storage compatibility;
// bundle and UI projections ask for the requested locale.
var fieldCatalog = map[string]fieldCatalogEntry{
	"name":         {placeholder: localizedText{"例如：张三", "e.g. Alex Chen", "例：山田太郎"}},
	"display_name": {placeholder: localizedText{"例如：小张", "e.g. Alex", "例：太郎"}},
	"alias":        {placeholder: localizedText{"例如：本人 / 工作", "e.g. Personal / Work", "例：個人 / 仕事"}},
	"phone":        {placeholder: localizedText{"例如：13812345678", "e.g. +1 555 010 2030", "例：090-1234-5678"}},
	"purpose": {
		options: localizedOptions{
			zhHans: []string{"个人主力", "工作", "备用", "家庭", "注册专用"},
			en:     []string{"Primary", "Work", "Backup", "Family", "Registration Only"},
			ja:     []string{"メイン（個人）", "仕事用", "予備", "家族用", "登録専用"},
		},
		placeholder: localizedText{"例如：个人主力 / 工作 / 备用", "e.g. Primary / Work / Backup", "例：メイン / 仕事 / 予備"},
	},
	"email":     {placeholder: localizedText{"例如：name@example.com", "e.g. name@example.com", "例：name@example.com"}},
	"recipient": {placeholder: localizedText{"例如：张三", "e.g. Alex Chen", "例：山田太郎"}},
	"province":  {placeholder: localizedText{"例如：浙江省", "e.g. California", "例：東京都"}},
	"city":      {placeholder: localizedText{"例如：杭州市", "e.g. San Francisco", "例：渋谷区"}},
	"district":  {placeholder: localizedText{"例如：西湖区", "e.g. Downtown", "例：神南"}},
	"detail":    {placeholder: localizedText{"例如：文三路 100 号 2 幢 301", "e.g. 100 Market St, Apt 301", "例：神南1-2-3 マンション101"}},
	"postal_code": {
		placeholder: localizedText{"留空按城市自动补全", "Auto-filled from city if blank", "空欄なら市区町村から自動補完"},
	},
	"address_type": {
		options: localizedOptions{
			zhHans: []string{"家里", "公司", "父母家", "学校", "驿站/代收点"},
			en:     []string{"Home", "Work", "Parents' Home", "School", "Pickup Station / Collection Point"},
			ja:     []string{"自宅", "会社", "実家", "学校", "受取拠点 / 代収窓口"},
		},
		placeholder: localizedText{"例如：公司 / 家里", "e.g. Work / Home", "例：会社 / 自宅"},
	},
	"title":           {placeholder: localizedText{"例如：公司全称", "e.g. Company legal name", "例：請求書の宛名"}},
	"tax_id":          {placeholder: localizedText{"按税务登记信息填写", "Tax ID as registered", "税務登録の番号を入力"}},
	"company_address": {placeholder: localizedText{"例如：公司注册地址", "e.g. Registered company address", "例：会社の登記住所"}},
	"company_phone":   {placeholder: localizedText{"例如：0571-12345678", "e.g. +1 555 010 2030", "例：03-1234-5678"}},
	"bank": {
		options:     bankOptions,
		placeholder: localizedText{"例如：工商银行 / 招商银行 / HSBC", "e.g. ICBC / Citibank / HSBC", "例：工商銀行 / 招商銀行 / HSBC"},
	},
	"bank_account": {placeholder: localizedText{"按银行账号填写", "Bank account number", "口座番号を入力"}},
	"account_alias": {
		placeholder: localizedText{"例如：工资卡 / 报销卡", "e.g. Payroll / Reimbursement", "例：給与カード / 経費精算用"},
	},
	"branch": {placeholder: localizedText{"例如：高新支行", "e.g. Downtown branch", "例：本店営業部"}},
	"card_type": {
		options: localizedOptions{
			zhHans: []string{"储蓄卡", "信用卡", "准贷记卡", "社保金融卡", "联名卡", "虚拟卡"},
			en:     []string{"Debit Card", "Credit Card", "Quasi-Credit Card", "Social Security Financial Card", "Co-Branded Card", "Virtual Card"},
			ja:     []string{"デビットカード", "クレジットカード", "準クレジットカード", "社会保障金融カード", "提携カード", "バーチャルカード"},
		},
		placeholder: localizedText{"例如：储蓄卡 / 信用卡", "e.g. Debit / Credit", "例：デビット / クレジット"},
	},
	"card_network": {
		options: localizedOptions{
			zhHans: []string{"银联 UnionPay", "Visa", "Mastercard", "American Express", "JCB", "Discover", "银联 + Visa", "银联 + Mastercard", "银联 + JCB", "银联 + 运通"},
			en:     []string{"UnionPay", "Visa", "Mastercard", "American Express", "JCB", "Discover", "UnionPay + Visa", "UnionPay + Mastercard", "UnionPay + JCB", "UnionPay + American Express"},
			ja:     []string{"UnionPay（銀聯）", "Visa", "Mastercard", "American Express", "JCB", "Discover", "UnionPay + Visa", "UnionPay + Mastercard", "UnionPay + JCB", "UnionPay + American Express"},
		},
		placeholder: localizedText{"例如：银联 / Visa / Mastercard", "e.g. UnionPay / Visa / Mastercard", "例：UnionPay / Visa / Mastercard"},
	},
	"holder_name": {placeholder: localizedText{"例如：张三", "e.g. Alex Chen", "例：山田太郎"}},
	"card_number": {placeholder: localizedText{"按卡号填写", "Card number", "カード番号を入力"}},
	"doc_type": {
		options: localizedOptions{
			zhHans: []string{"居民身份证", "护照", "机动车驾驶证", "港澳通行证", "台湾通行证", "社保卡", "户口本", "居住证", "出生医学证明", "结婚证", "学历学位证", "职业资格证", "回乡证/台胞证", "外国人永久居留证"},
			en: []string{
				"ID Card", "Passport", "Driver's License", "HK/Macao Pass", "Taiwan Pass",
				"Social Security Card", "Household Register", "Residence Permit", "Birth Certificate",
				"Marriage Certificate", "Academic Degree Certificate", "Vocational Qualification Certificate",
				"Home Return Permit / Taiwan Compatriot Permit", "Permanent Residence Permit for Foreigners",
			},
			ja: []string{
				"居民身分証", "パスポート", "運転免許証", "香港・マカオ通行証", "台湾通行証",
				"社会保障カード", "戸口簿", "居住証", "出生医学証明", "結婚証", "学歴・学位証明書",
				"職業資格証", "帰郷証 / 台湾同胞証", "外国人永久居留証",
			},
		},
		placeholder: localizedText{"例如：护照 / 身份证 / 驾照", "e.g. Passport / ID Card / Driver's License", "例：パスポート / 身分証 / 運転免許証"},
	},
	"doc_number":        {placeholder: localizedText{"按证件原文填写", "Document number as printed", "記載された番号を入力"}},
	"issuing_authority": {placeholder: localizedText{"例如：出入境管理局", "e.g. Passport Office", "例：パスポート発行当局"}},
	"issue_date":        {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"expiry_date":       {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"birthday":          {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"inspection_expiry": {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"insurance_expiry":  {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"effective_date":    {placeholder: localizedText{"YYYY-MM-DD", "YYYY-MM-DD", "YYYY-MM-DD"}},
	"service_type": {
		options: localizedOptions{
			zhHans: []string{"社保", "公积金", "医保", "电费", "水费", "燃气", "宽带", "物业", "供暖"},
			en:     []string{"Social Security", "Housing Provident Fund", "Medical Insurance", "Electricity", "Water", "Gas", "Broadband", "Property Management", "Heating"},
			ja:     []string{"社会保険", "住宅積立基金", "医療保険", "電気", "水道", "ガス", "ブロードバンド", "物件管理", "暖房"},
		},
		placeholder: localizedText{"例如：社保 / 公积金 / 电费 / 燃气", "e.g. Social Security / Electricity / Gas", "例：社会保険 / 電気 / ガス"},
	},
	"provider":       {placeholder: localizedText{"例如：社保局 / 电力公司", "e.g. Social security office / utility company", "例：社会保険事務所 / 電力会社"}},
	"account_number": {placeholder: localizedText{"账号 / 户号", "Account or meter ID", "口座番号・お客様番号を入力"}},
	"note":           {placeholder: localizedText{"可选备注", "Optional notes", "任意のメモ"}},
	"blood_type": {
		options: localizedOptions{
			zhHans: []string{"A 型", "B 型", "AB 型", "O 型", "Rh 阴性", "未知"},
			en:     []string{"A", "B", "AB", "O", "Rh-negative", "Unknown"},
			ja:     []string{"A型", "B型", "AB型", "O型", "Rh陰性", "不明"},
		},
		placeholder: localizedText{"例如：A 型 / O 型 / Rh 阴性", "e.g. A / O / Rh-negative", "例：A型 / O型 / Rh陰性"},
	},
	"allergies":               {placeholder: localizedText{"例如：青霉素过敏 / 无", "e.g. Penicillin / None", "例：ペニシリン / なし"}},
	"medical_notes":           {placeholder: localizedText{"例如：既往病史 / 常备药", "e.g. Conditions / regular medication", "例：既往歴 / 常用薬"}},
	"emergency_contact_name":  {placeholder: localizedText{"例如：张三", "e.g. Alex Chen", "例：山田花子"}},
	"emergency_contact_phone": {placeholder: localizedText{"例如：13812345678", "e.g. +1 555 010 2030", "例：090-1234-5678"}},
	"emergency_relation": {
		options:     relationOptions,
		placeholder: relationPlaceholder,
	},
	"relation": {
		options:     relationOptions,
		placeholder: relationPlaceholder,
	},
	"alt_phone": {placeholder: localizedText{"例如：13912345678", "e.g. +1 555 010 2030", "例：080-1234-5678"}},
	"address":   {placeholder: localizedText{"例如：常用联系地址", "e.g. Frequently used address", "例：よく使う住所"}},
	"category":  {placeholder: localizedText{"例如：车辆 / 保险 / 会员", "e.g. Vehicle / Insurance / Membership", "例：車両 / 保険 / 会員"}},
	"label_1":   {placeholder: localizedText{"例如：字段名 1", "e.g. Field label 1", "例：項目名 1"}},
	"value_1":   {placeholder: localizedText{"字段值 1", "Field value 1", "項目値 1"}},
	"label_2":   {placeholder: localizedText{"例如：字段名 2", "e.g. Field label 2", "例：項目名 2"}},
	"value_2":   {placeholder: localizedText{"字段值 2", "Field value 2", "項目値 2"}},
	"label_3":   {placeholder: localizedText{"例如：字段名 3", "e.g. Field label 3", "例：項目名 3"}},
	"value_3":   {placeholder: localizedText{"字段值 3", "Field value 3", "項目値 3"}},
	"entries": {placeholder: localizedText{
		"每行一条「字段名：内容」，不限行数\n例如：\n车牌号：粤B·88888\n车险单号：INS-2026-001",
		"One \"Field: Value\" per line\ne.g.\nLicense Plate: ABC-1234\nPolicy ID: INS-2026-001",
		"1行につき1項目を「項目名：内容」で入力\n例：\n車両番号：品川300あ12-34\n証券番号：INS-2026-001",
	}},
	"plate_number":  {placeholder: localizedText{"例如：沪A·88888", "e.g. ABC-1234", "例：品川300あ12-34"}},
	"model":         {placeholder: localizedText{"例如：家用轿车 / Model 3", "e.g. Civic / Model 3", "例：Civic / Model 3"}},
	"vin":           {placeholder: localizedText{"按车架号填写", "Vehicle identification number", "車台番号を入力"}},
	"engine_number": {placeholder: localizedText{"按发动机号填写", "Engine number", "エンジン番号を入力"}},
	"insurer": {
		options:     insurerOptions,
		placeholder: localizedText{"例如：平安 / PICC / 友邦 AIA", "e.g. Ping An / PICC / AIA", "例：PICC / AIA / 平安保険"},
	},
	"policy_type": {
		options: localizedOptions{
			zhHans: []string{"车险", "百万医疗险", "重疾险", "意外险", "定期寿险", "家财险", "旅行险", "惠民保"},
			en:     []string{"Auto Insurance", "Million-Dollar Medical Insurance", "Critical Illness Insurance", "Accident Insurance", "Term Life Insurance", "Home Property Insurance", "Travel Insurance", "Huiminbao Health Insurance"},
			ja:     []string{"自動車保険", "高額医療保険", "重大疾病保険", "傷害保険", "定期生命保険", "家財保険", "旅行保険", "惠民保（地域医療保険）"},
		},
		placeholder: localizedText{"例如：车险 / 重疾险 / 意外险", "e.g. Auto / Critical Illness / Accident", "例：自動車保険 / 重大疾病保険 / 傷害保険"},
	},
	"insured_person": {placeholder: localizedText{"例如：张三", "e.g. Alex Chen", "例：山田太郎"}},
	"policy_number":  {placeholder: localizedText{"按保单号填写", "Policy number", "証券番号を入力"}},
	"claim_phone":    {placeholder: localizedText{"例如：95511", "e.g. +1 555 010 2030", "例：0120-123-456"}},
	"program": {
		options: localizedOptions{
			zhHans: []string{"中国国航", "东方航空", "南方航空", "海南航空", "国泰航空", "万豪旅享家", "希尔顿荣誉客会", "洲际 IHG", "凯悦天地", "华住会", "山姆会员店", "Costco", "京东 Plus", "淘宝 88VIP"},
			en: []string{
				"Air China", "China Eastern Airlines", "China Southern Airlines", "Hainan Airlines",
				"Cathay Pacific", "Marriott Bonvoy", "Hilton Honors", "IHG One Rewards", "World of Hyatt",
				"Huazhu Rewards", "Sam's Club", "Costco", "JD Plus", "Taobao 88VIP",
			},
			ja: []string{
				"中国国際航空", "中国東方航空", "中国南方航空", "海南航空", "キャセイパシフィック航空",
				"マリオット・ボンヴォイ", "ヒルトン・オナーズ", "IHG One Rewards", "ワールド・オブ・ハイアット",
				"華住会", "サムズクラブ", "コストコ", "京東PLUS", "淘宝 88VIP",
			},
		},
		placeholder: localizedText{"例如：国航 / 万豪 / 山姆", "e.g. Air China / Marriott / Costco", "例：Air China / Marriott / Costco"},
	},
	"member_number": {placeholder: localizedText{"按会员号 / 卡号填写", "Membership or card number", "会員番号・カード番号を入力"}},
	"tier": {
		options: localizedOptions{
			zhHans: []string{"普通会员", "银卡", "金卡", "白金卡", "钻石卡", "黑卡 / VIP"},
			en:     []string{"Standard Member", "Silver", "Gold", "Platinum", "Diamond", "Black Card / VIP"},
			ja:     []string{"一般会員", "シルバー", "ゴールド", "プラチナ", "ダイヤモンド", "ブラックカード / VIP"},
		},
		placeholder: localizedText{"例如：金卡 / 白金卡", "e.g. Gold / Platinum", "例：ゴールド / プラチナ"},
	},
	"bound_phone": {placeholder: localizedText{"例如：13812345678", "e.g. +1 555 010 2030", "例：090-1234-5678"}},
}

// Placeholder returns the built-in hint for a field key in the requested
// locale. Callers handling custom types must not use it.
func Placeholder(key, locale string) string {
	entry, ok := fieldCatalog[key]
	if !ok {
		return ""
	}
	return entry.placeholder.value(locale)
}

func applyFieldCatalog(spec FieldSpec) FieldSpec {
	entry, ok := fieldCatalog[spec.Key]
	if !ok {
		return spec
	}
	spec.builtin = true
	spec.Placeholder = entry.placeholder.value("zh-Hans")
	if len(entry.options.zhHans) > 0 {
		spec.Widget = WidgetSelect
		spec.AllowCustom = true
		spec.Options = slices.Clone(entry.options.zhHans)
	}
	return spec
}

// LocalizedOptions projects the Chinese default options into locale. Custom
// type fields keep their own closed option list.
func (spec FieldSpec) LocalizedOptions(locale string) []string {
	if spec.builtin && spec.AllowCustom {
		if entry, ok := fieldCatalog[spec.Key]; ok {
			return entry.options.values(locale)
		}
	}
	return spec.Options
}

// LocalizedPlaceholder returns a built-in field hint. Custom type fields have
// no built-in placeholder, even when their key matches a built-in field.
func (spec FieldSpec) LocalizedPlaceholder(locale string) string {
	if !spec.builtin {
		return ""
	}
	if value := Placeholder(spec.Key, locale); value != "" {
		return value
	}
	return spec.Placeholder
}
