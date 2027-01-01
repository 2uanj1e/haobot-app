// technical are log lines that only say how a call's sound went.
export const technical = /^(【[^】]+】)?(通话音频统计|AI 语音)：/;

// routine are log lines left to the 日志 page: reconnects, and notes already
// shown as calls.
export const routine = /^【[^】]+】(已连接模组|AI 助手通话小结)/;
