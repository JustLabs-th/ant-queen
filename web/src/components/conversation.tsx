import type { ChatMessage } from "@/lib/inference";
import { pretty } from "@/lib/inference";
import { Empty } from "./ui";

const roles: Record<string, string> = {
  system: "System",
  user: "User",
  assistant: "Assistant",
  tool: "Tool result",
};

export function Conversation({
  messages,
  streaming = false,
}: {
  messages: ChatMessage[];
  streaming?: boolean;
}) {
  if (!messages.length)
    return (
      <Empty title="No conversation content.">
        <p>The gateway may have rejected this request before inference.</p>
      </Empty>
    );
  return (
    <div className="conversation">
      {messages.map((m, i) => (
        <article key={i} className={`message message-${m.role}`}>
          <div className="message-role">
            {roles[m.role] ?? m.role}
            {m.tool_call_id ? <code>{m.tool_call_id}</code> : null}
            {streaming && i === messages.length - 1 ? (
              <span className="stream-indicator" role="status">
                Generating…
              </span>
            ) : null}
          </div>
          {m.content ? <div className="message-text">{m.content}</div> : null}
          {m.tool_calls?.map((tool, n) => (
            <div className="tool-block" key={`${tool.id}-${n}`}>
              <strong>{tool.function?.name || "Tool call"}</strong>
              <small className="mono">{tool.id}</small>
              <pre>{pretty(tool.function?.arguments || "{}")}</pre>
            </div>
          ))}
        </article>
      ))}
    </div>
  );
}
