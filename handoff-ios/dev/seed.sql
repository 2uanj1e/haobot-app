-- 样例短信和通话，照 A 版效果图。时间都从现在往回算。
-- 单卡时 @other_card 也指向主号；直接执行本文件仍使用两张卡。
-- 先是一年里的旧短信，凑够好几段（100 条一段）
WITH RECURSIVE n(i) AS (SELECT 250 UNION ALL SELECT i - 1 FROM n WHERE i > 10)
INSERT INTO messages (sender, peer, device_id, body, sent_at, received_at, parts, complete, read)
SELECT '10086', '10086', iif(i % 2, '866000000001001', coalesce(@other_card, '866000000001002')),
	'【中国移动】第 ' || (251 - i) || ' 条旧短信：您的套餐使用情况已更新，可登录中国移动 App 查看。',
	unixepoch() - i * 86400, unixepoch() - i * 86400, 1, 1, 1
FROM n ORDER BY i DESC;

INSERT INTO messages (device_id, peer, sender, direction, status, error, read, sent_at, received_at, parts, complete, body)
SELECT device, peer, peer, direction, status, error, read, unixepoch() - minutes * 60, unixepoch() - minutes * 60, 1, 1, body FROM (
	SELECT 0 AS n, '' AS device, '' AS peer, '' AS direction, '' AS status, '' AS error, 0 AS read, 0 AS minutes, '' AS body WHERE 0
	UNION ALL SELECT 1, '866000000001001', '13900000004', 'in', '', '', 1, 8650, '上次那个羽毛球场还订得到吗？'
	UNION ALL SELECT 2, '866000000001001', '13900000004', 'out', 'sent', '', 1, 8640, '订得到，周六下午三点'
	UNION ALL SELECT 3, '866000000001001', '13900000004', 'in', '', '', 1, 5770, '周末打球，来不来？'
	UNION ALL SELECT 4, '866000000001001', '13900000004', 'out', 'failed', '运营商拒收', 1, 5760, '来，我带两副拍子'
	UNION ALL SELECT 5, '866000000001001', '02012345678', 'in', '', '', 1, 4320, '本周六上午九点到十一点停水，请提前储水。'
	UNION ALL SELECT 6, coalesce(@other_card, '866000000001002'), '10086', 'in', '', '', 1, 1500, '【中国移动】您本月话费账单已出，共 58.00 元。'
	UNION ALL SELECT 7, '866000000001001', '13900000003', 'out', 'sent', '', 1, 1470, '冰箱麻烦明天送'
	UNION ALL SELECT 8, '866000000001001', '13900000003', 'in', '', '', 1, 1460, '好的，明天十点送到，到楼下打给您'
	UNION ALL SELECT 9, '866000000001001', '12306', 'in', '', '', 1, 49, '【铁路12306】验证码：702618，您正在登录，请不要告诉别人。'
	UNION ALL SELECT 10, '866000000001001', '95555', 'in', '', '', 0, 15, '【招商银行】验证码384921，您正在登录手机银行，5分钟内有效，请不要告诉别人。'
) ORDER BY n;

-- A conversation a little longer than the page. It opened moved sideways, without its left margin.
INSERT INTO messages (sender, peer, device_id, body, category, sent_at, received_at, parts, complete, read)
SELECT '10010', '10010', '866000000001001', body, '营销推广', unixepoch() - minutes * 60, unixepoch() - minutes * 60, 2, 1, 1 FROM (
	SELECT 18720 AS minutes, '尊敬的客户，您好！您昨天在营业厅办理了宽带移机，诚邀您点击 https://example.com/survey/first 给这次服务打分，预计不超过一分钟。您的意见会帮助我们改进，也会转给当天为您办理的同事。如果已经评价过，请忽略这条短信。回复 T 可不再接收评价邀请。【示例运营商】' AS body
	UNION ALL SELECT 18660, '尊敬的客户，您好！感谢您使用手机营业厅的智能助理，请对我们的服务进行评价：https://example.com/survey/second ，评价后可以参加抽奖，结果会在下个月月初用短信通知。如果已经评价过，请忽略这条短信。感谢您的支持，回复 T 可不再接收评价邀请。【示例运营商】'
	UNION ALL SELECT 17280, '尊敬的客户，您好！您今天接听了客服电话（工号：0000001），请点击链接对本次通话进行评价：https://example.com/survey/third ，这个链接三天内有效。如果已经评价过，请忽略这条短信。感谢您的支持，回复 T 可不再接收评价邀请。【示例运营商】'
) ORDER BY minutes DESC;

INSERT INTO calls (device_id, peer, number, direction, status, started_at, answered_at, ended_at, seen, handled_by, recording, summary, transcript)
SELECT device, peer, peer, direction, status, unixepoch() - minutes * 60,
	iif(talk > 0, unixepoch() - minutes * 60 + ring, 0), unixepoch() - minutes * 60 + ring + talk, seen, handled, recording, summary, transcript FROM (
	SELECT 0 AS n, '' AS device, '' AS peer, '' AS direction, '' AS status, 0 AS minutes, 0 AS ring, 0 AS talk, 0 AS seen, '' AS handled, '' AS recording, '' AS summary, '' AS transcript WHERE 0
	UNION ALL SELECT 1, coalesce(@other_card, '866000000001002'), '13900000004', 'out', 'canceled', 4330, 20, 0, 1, '', '', '', ''
	UNION ALL SELECT 2, '866000000001001', '13900000004', 'in', 'completed', 4300, 6, 133, 1, '', '', '', ''
	UNION ALL SELECT 3, '866000000001001', '02012345678', 'in', 'rejected', 2900, 4, 0, 1, '', '', '', ''
	UNION ALL SELECT 4, '866000000001001', '13900000004', 'out', 'completed', 1600, 9, 48, 1, '', '', '', ''
	UNION ALL SELECT 5, '866000000001001', '17000000005', 'in', 'completed', 160, 20, 15, 1, 'assistant', 'sample.wav',
		'{"caller":"某贷款公司","purpose":"推销贷款","urgency":"低","callback":"不需要","category":"推销广告","brief":"推销贷款，聊了两句就挂了"}',
		'[{"role":"assistant","text":"您好，请问有什么事？","final":true,"at":"2026-12-11T03:48:01Z"},{"role":"caller","text":"您好，我们这边有一笔低息贷款。","final":true,"at":"2026-12-11T03:48:05Z"},{"role":"assistant","text":"不需要，谢谢，再见。","final":true,"at":"2026-12-11T03:48:11Z"}]'
	UNION ALL SELECT 6, '866000000001001', '13900000003', 'in', 'completed', 60, 20, 42, 1, 'assistant', 'sample.wav',
		'{"caller":"张师傅","purpose":"送冰箱","urgency":"中","callback":"今天回个电话","category":"快递外卖","brief":"明天十点送冰箱，问家里有没有人"}',
		'[{"role":"assistant","text":"您好，请问是哪位？","final":true,"at":"2026-12-11T05:20:01Z"},{"role":"caller","text":"你好，我是送冰箱的张师傅。明天上午十点送过去，家里有人吗？","final":true,"at":"2026-12-11T05:20:07Z"},{"role":"assistant","text":"好的，我转告他，让他给您回电话。","final":true,"at":"2026-12-11T05:20:15Z"}]'
	UNION ALL SELECT 7, '866000000001001', '075512345678', 'in', 'missed', 18, 8, 0, 0, '', '', '', ''
) ORDER BY n;
-- One of each kind; the others are from before it was kept.
UPDATE calls SET codec = 'EVS', rate = 32000 WHERE direction = 'out' AND status = 'completed';
UPDATE calls SET codec = 'AMR-WB', rate = 16000 WHERE peer = '13900000003' AND status = 'completed';
UPDATE calls SET rate = 8000 WHERE peer = '17000000005' AND status = 'completed';
