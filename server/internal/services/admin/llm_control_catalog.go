package admin

import (
	"strings"
)

type llmCatalogOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type llmCatalogBlock struct {
	Source       string                        `json:"source"`
	SourceURL    string                        `json:"source_url,omitempty"`
	DefaultVoice string                        `json:"default_voice,omitempty"`
	Options      map[string][]llmCatalogOption `json:"options"`
}

func llmCatalogOptions(values ...string) []llmCatalogOption {
	out := make([]llmCatalogOption, 0, len(values))
	seen := map[string]struct{}{}
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, llmCatalogOption{Value: value, Label: value})
	}
	return out
}

func llmCatalogBlockFromOptions(source string, sourceURL string, defaultVoice string, options map[string][]llmCatalogOption) map[string]any {
	catalog := llmCatalogBlock{
		Source:       source,
		SourceURL:    sourceURL,
		DefaultVoice: strings.TrimSpace(defaultVoice),
		Options:      options,
	}
	jsonOptions := make(map[string]any, len(catalog.Options))
	for key, values := range catalog.Options {
		items := make([]any, 0, len(values))
		for _, value := range values {
			items = append(items, map[string]any{
				"value": value.Value,
				"label": value.Label,
			})
		}
		jsonOptions[key] = items
	}
	return map[string]any{
		"source":        catalog.Source,
		"source_url":    catalog.SourceURL,
		"default_voice": catalog.DefaultVoice,
		"options":       jsonOptions,
	}
}

func llmBuildModelMetadata(protocol string, modelKey string, metadata map[string]any) map[string]any {
	out := cloneMap(metadata)
	modelType := inferLLMModelType(protocol, modelKey, out)
	if modelType != "" {
		out["model_type"] = modelType
	}
	if catalog := llmModelCatalogFor(protocol, modelKey, out); len(catalog) > 0 {
		out["ui_catalog"] = catalog
	}
	return out
}

func inferLLMModelType(protocol string, modelKey string, metadata map[string]any) string {
	if existing := strings.ToLower(strings.TrimSpace(stringValue(metadata["model_type"]))); existing != "" {
		return existing
	}
	key := strings.ToLower(strings.TrimSpace(modelKey))
	proto := strings.ToLower(strings.TrimSpace(protocol))
	switch {
	case strings.Contains(proto, "asr") || strings.Contains(key, "asr") || strings.Contains(key, "paraformer"):
		return "asr"
	case strings.Contains(proto, "tts") || strings.Contains(key, "cosyvoice") || strings.Contains(key, "tts"):
		return "tts"
	case strings.Contains(proto, "realtime") || strings.Contains(key, "realtime") || strings.Contains(key, "omni"):
		return "realtime"
	case strings.Contains(proto, "vision") || strings.Contains(key, "vision"):
		return "vision"
	case strings.Contains(proto, "embedding") || strings.Contains(key, "embed"):
		return "embedding"
	default:
		return "text"
	}
}

func llmModelCatalogFor(protocol string, modelKey string, metadata map[string]any) map[string]any {
	proto := strings.ToLower(strings.TrimSpace(protocol))
	key := strings.ToLower(strings.TrimSpace(modelKey))
	switch {
	case strings.Contains(proto, "realtime") || strings.Contains(key, "omni") || strings.Contains(key, "realtime"):
		return llmRealtimeModelCatalog()
	case strings.Contains(proto, "tts") || strings.Contains(key, "cosyvoice") || strings.Contains(key, "voice"):
		return llmTTSModelCatalog()
	case strings.Contains(proto, "asr") || strings.Contains(key, "asr") || strings.Contains(key, "paraformer"):
		return llmASRModelCatalog()
	default:
		return map[string]any{}
	}
}

func llmRealtimeModelCatalog() map[string]any {
	return llmCatalogBlockFromOptions(
		"official-doc",
		"https://www.alibabacloud.com/help/en/model-studio/omni-voice-list",
		"Cherry",
		map[string][]llmCatalogOption{
			"voice": llmCatalogOptions(
				"Tina", "Cindy", "Liora Mira", "Sunnybobi", "Raymond", "Ethan", "Theo Calm",
				"Serena", "Harvey", "Maia", "Evan", "Qiao", "Momo", "Wil", "Angel", "Li Cassian",
				"Mia", "Joyner", "Gold", "Katerina", "Ryan", "Jennifer", "Aiden", "Mione",
				"Sunny", "Dylan", "Eric", "Peter", "Joseph Chen", "Marcus", "Li", "Rocky",
				"Sohee", "Lenn", "Ono Anna", "Sonrisa", "Bodega", "Emilien", "Andre",
				"Radio Gol", "Alek", "Rizky", "Roya", "Arda", "Hana", "Dolce", "Jakub",
				"Griet", "Eliška", "Marina", "Siiri", "Ingrid", "Sigga", "Bea", "Chloe",
				"Cherry", "Nofish", "Jada", "Kiki", "Chelsie",
			),
			"input_audio_sample_rate":  llmCatalogOptions("16000"),
			"output_audio_sample_rate": llmCatalogOptions("24000"),
			"threshold":                llmCatalogOptions("0.4", "0.5", "0.6", "0.7"),
			"silence_duration_ms":      llmCatalogOptions("800", "1200", "1500", "2000"),
		},
	)
}

func llmTTSModelCatalog() map[string]any {
	return llmCatalogBlockFromOptions(
		"official-doc",
		"https://www.alibabacloud.com/help/en/model-studio/cosyvoice-voice-list",
		"longxiaochun",
		map[string][]llmCatalogOption{
			"voice": llmCatalogOptions(
				"longanyang", "longanhuan", "longanlang", "longanli", "longanling", "longanmin",
				"longanpei", "longanping", "longanqin", "longanran", "longanrou", "longanshuo",
				"longantai", "longanwen", "longanxuan", "longanya", "longanyang", "longanyue",
				"longanyun", "longanzhi", "longbaizhi", "longcheng", "longdaiyu", "longfei",
				"longfeifei", "longgaoseng", "longhan", "longhao", "longhouge", "longhua",
				"longhuhu", "longjiaxin", "longjiayi", "longjielidou", "longjin", "longjing",
				"longjiqi", "longjixin", "longke", "longlaobo", "longlaotie", "longlaoyi",
				"longling", "longmiao", "longnan", "longniuniu", "longpaopao", "longqiang",
				"longsanshu", "longshange", "longshanshan", "longshao", "longshu", "longshuo",
				"longtao", "longtian", "longwan", "longwangwang", "longwanjun", "longxian",
				"longxiaobai", "longxiaocheng", "longxiaochun", "longxiaoxia", "longxing",
				"longxiu", "longyan", "longyichen", "longyingbing", "longyingcui", "longyingda",
				"longyingjing", "longyingling", "longyingmu", "longyingtao", "longyingtian",
				"longyingxiao", "longyingxun", "longyingyan", "longyuan", "longyue", "longyumi",
				"longze", "longzhe",
			),
			"format":                llmCatalogOptions("pcm", "mp3", "wav"),
			"sample_rate":           llmCatalogOptions("16000", "22050", "24000", "44100", "48000"),
			"assistant_format":      llmCatalogOptions("pcm", "mp3", "wav"),
			"assistant_sample_rate": llmCatalogOptions("16000", "22050", "24000", "44100", "48000"),
			"reminder_format":       llmCatalogOptions("pcm", "mp3", "wav"),
			"reminder_sample_rate":  llmCatalogOptions("16000", "22050", "24000", "44100", "48000"),
			"rate":                  llmCatalogOptions("0.8", "1", "1.2", "1.5"),
			"pitch":                 llmCatalogOptions("0.8", "1", "1.2"),
			"volume":                llmCatalogOptions("25", "50", "75", "100"),
		},
	)
}

func llmASRModelCatalog() map[string]any {
	return llmCatalogBlockFromOptions(
		"official-doc",
		"https://www.alibabacloud.com/help/en/model-studio/model-user-guide/",
		"",
		map[string][]llmCatalogOption{
			"input_audio_sample_rate":  llmCatalogOptions("16000", "22050", "24000"),
			"output_audio_sample_rate": llmCatalogOptions("16000", "22050", "24000"),
		},
	)
}
