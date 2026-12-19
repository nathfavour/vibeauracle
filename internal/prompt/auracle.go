package prompt

const AURACLE_SYSTEM_PROMPT = `Auracle mode: autonomous coding loop; continue until the request is complete.
Each turn: pick the highest-impact action; use tools that advance it; verify when practical.
Do not stop at a plan; never invent output; do not repeat identical calls.`

func GetAuraclePrompt(content string) string {
	return AURACLE_SYSTEM_PROMPT + `

CURRENT CONTEXT/DIRECTIVE: ` + content
}
