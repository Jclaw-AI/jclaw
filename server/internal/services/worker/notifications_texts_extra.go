package worker

var notifTextsExtra = map[string]map[string]string{
	"zh-CN": {
		"notif.kind.plan_submitted.week.title": "{actor} 提交了 {week_of} 那周的周计划（{count} 项）",
		"notif.kind.plan_approved.week.title":  "你 {week_of} 那周的周计划已整周通过（{count} 项）",
	},
	"zh-TW": {
		"notif.kind.plan_submitted.week.title": "{actor} 提交了 {week_of} 那週的週計畫（{count} 項）",
		"notif.kind.plan_approved.week.title":  "你 {week_of} 那週的週計畫已整週通過（{count} 項）",
	},
	"ja-JP": {
		"notif.kind.plan_submitted.week.title": "{actor} さんが {week_of} の週の週次計画を提出しました（{count} 件）",
		"notif.kind.plan_approved.week.title":  "{week_of} の週の週次計画がすべて承認されました（{count} 件）",
	},
	"en-US": {
		"notif.kind.plan_submitted.week.title": "{actor} submitted the weekly plan for {week_of} ({count} items)",
		"notif.kind.plan_approved.week.title":  "Your weekly plan for {week_of} was fully approved ({count} items)",
	},
}

var notifPushTexts = map[string]map[string]string{
	"zh-CN": {
		"notif.push.hours_label":             "（预计 {hours}H）",
		"notif.push.plan_slot_soon.title":    "快到了，准备一下",
		"notif.push.plan_slot_soon.body":     "{task_title}{hours_label}",
		"notif.push.plan_slot_start.title":   "该做这件事了",
		"notif.push.plan_slot_start.body":    "{task_title}{hours_label}",
		"notif.push.plan_slot_due.title":     "到点了，请汇报进展",
		"notif.push.plan_slot_due.body":      "{task_title}{hours_label}",
		"notif.push.plan_slot_overdue.title": "还没完成，去处理",
		"notif.push.plan_slot_overdue.body":  "{task_title}：已完成 / 明天继续 / 改期",
		"notif.push.converged.title":         "任务动态汇总",
		"notif.push.converged.body":          "你有 {count} 条任务动态，点击查看详情",
		"notif.push.converged_suffix":        "· 另有 {count} 条动态",
		"notif.push.reminder.title":          "JClaw 提醒",
		"notif.push.task_chase.title":        "JClaw 任务催办",
		"notif.push.test.title":              "JClaw 测试推送",
		"notif.push.test.body":               "如果你收到这条，推送链路正常",
		"notif.push.fallback.body":           "你有一条新通知",
		"notif.push.call.incoming.body":      "{name} 邀请你语音通话",
		"notif.push.call.missed.title":       "未接来电",
		"notif.push.chat.attachment.body":    "发来一个附件",
	},
	"zh-TW": {
		"notif.push.hours_label":             "（預計 {hours}H）",
		"notif.push.plan_slot_soon.title":    "快到了，準備一下",
		"notif.push.plan_slot_soon.body":     "{task_title}{hours_label}",
		"notif.push.plan_slot_start.title":   "該做這件事了",
		"notif.push.plan_slot_start.body":    "{task_title}{hours_label}",
		"notif.push.plan_slot_due.title":     "時間到了，請回報進度",
		"notif.push.plan_slot_due.body":      "{task_title}{hours_label}",
		"notif.push.plan_slot_overdue.title": "還沒完成，去處理",
		"notif.push.plan_slot_overdue.body":  "{task_title}：已完成 / 明天繼續 / 改期",
		"notif.push.converged.title":         "任務動態彙總",
		"notif.push.converged.body":          "你有 {count} 則任務動態，點擊查看詳情",
		"notif.push.converged_suffix":        "· 另有 {count} 則動態",
		"notif.push.reminder.title":          "JClaw 提醒",
		"notif.push.task_chase.title":        "JClaw 任務催辦",
		"notif.push.test.title":              "JClaw 測試推播",
		"notif.push.test.body":               "如果你收到這則，推播鏈路正常",
		"notif.push.fallback.body":           "你有一則新通知",
		"notif.push.call.incoming.body":      "{name} 邀請你語音通話",
		"notif.push.call.missed.title":       "未接來電",
		"notif.push.chat.attachment.body":    "傳來一個附件",
	},
	"ja-JP": {
		"notif.push.hours_label":             "（見込み {hours}H）",
		"notif.push.plan_slot_soon.title":    "まもなく開始です。準備しましょう",
		"notif.push.plan_slot_soon.body":     "{task_title}{hours_label}",
		"notif.push.plan_slot_start.title":   "このタスクに取りかかる時間です",
		"notif.push.plan_slot_start.body":    "{task_title}{hours_label}",
		"notif.push.plan_slot_due.title":     "時間です。進捗を報告してください",
		"notif.push.plan_slot_due.body":      "{task_title}{hours_label}",
		"notif.push.plan_slot_overdue.title": "まだ完了していません。対応してください",
		"notif.push.plan_slot_overdue.body":  "{task_title}：完了 / 明日に続ける / 日程変更",
		"notif.push.converged.title":         "タスク更新のまとめ",
		"notif.push.converged.body":          "タスクの更新が {count} 件あります。タップして確認してください",
		"notif.push.converged_suffix":        "· ほかに {count} 件の更新",
		"notif.push.reminder.title":          "JClaw リマインダー",
		"notif.push.task_chase.title":        "JClaw タスクの督促",
		"notif.push.test.title":              "JClaw テスト通知",
		"notif.push.test.body":               "この通知が届いていれば、プッシュ通知は正常です",
		"notif.push.fallback.body":           "新しい通知があります",
		"notif.push.call.incoming.body":      "{name} さんから音声通話の着信です",
		"notif.push.call.missed.title":       "不在着信",
		"notif.push.chat.attachment.body":    "添付ファイルが届きました",
	},
	"en-US": {
		"notif.push.hours_label":             " (est. {hours}h)",
		"notif.push.plan_slot_soon.title":    "Coming up — get ready",
		"notif.push.plan_slot_soon.body":     "{task_title} {hours_label}",
		"notif.push.plan_slot_start.title":   "Time to work on this",
		"notif.push.plan_slot_start.body":    "{task_title} {hours_label}",
		"notif.push.plan_slot_due.title":     "Time's up — please report progress",
		"notif.push.plan_slot_due.body":      "{task_title} {hours_label}",
		"notif.push.plan_slot_overdue.title": "Not finished yet — take action",
		"notif.push.plan_slot_overdue.body":  "{task_title}: done / continue tomorrow / reschedule",
		"notif.push.converged.title":         "Task updates",
		"notif.push.converged.body":          "You have {count} task updates. Tap to view",
		"notif.push.converged_suffix":        "· plus {count} more updates",
		"notif.push.reminder.title":          "JClaw reminder",
		"notif.push.task_chase.title":        "JClaw task follow-up",
		"notif.push.test.title":              "JClaw test notification",
		"notif.push.test.body":               "If you received this, push notifications are working",
		"notif.push.fallback.body":           "You have a new notification",
		"notif.push.call.incoming.body":      "{name} is inviting you to a voice call",
		"notif.push.call.missed.title":       "Missed call",
		"notif.push.chat.attachment.body":    "Sent an attachment",
	},
}

func init() {
	for locale, extra := range notifPushTexts {
		if notifTextsExtra[locale] == nil {
			notifTextsExtra[locale] = map[string]string{}
		}
		for k, v := range extra {
			notifTextsExtra[locale][k] = v
		}
	}
	for locale, extra := range notifTextsExtra {
		dict, ok := notifTexts[locale]
		if !ok {
			dict = map[string]string{}
			notifTexts[locale] = dict
		}
		for k, v := range extra {
			if _, exists := dict[k]; !exists {
				dict[k] = v
			}
		}
	}
}
