/** Match the Claude direct bridge's family selection. Do not repeat query credentials in the hint. */
export function claudeDirectPreview(raw: string): string {
  const value = raw.trim()
  if (!value) return ""
  try {
    const url = new URL(value.includes("://") ? value : "https://" + value)
    if (url.protocol !== "https:" && url.protocol !== "http:") return ""
    let path = url.pathname.replace(/\/+$/, "")
    const chat = /\/chat\/completions?$/i.test(path)
    if (!chat && !value.endsWith("#")) {
      if (path.endsWith("/v1/message")) path += "s"
      else if (!/\/messages?$/i.test(path)) path += /\/v\d+(beta\d*)?$/i.test(path) ? "/messages" : "/v1/messages"
    }
    return (chat ? "OpenAI Chat" : "Anthropic Messages") + " · " + url.host + path
  } catch {
    return ""
  }
}
