import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { AgentChatOverlayView, type AgentChatOverlayViewProps } from "@/features/coordinator/agent-chat-overlay";
import { makeIntakeJob } from "./coordinator-ui-fixtures";

function renderChat(overrides: Partial<AgentChatOverlayViewProps> = {}) {
  const noop = () => {};
  return renderToStaticMarkup(<AgentChatOverlayView
    chiefStatus={null}
    sessions={[]}
    selectedSessionId={null}
    onSelectSession={noop}
    cards={[]}
    chatEntries={[]}
    intakeJobs={[makeIntakeJob()]}
    runners={[]}
    chiefProfile=""
    onChangeChiefProfile={noop}
    enabled
    busyAction={null}
    onEnqueueIntake={noop}
    onWake={noop}
    onResetSession={noop}
    onDecideCard={noop}
    onClose={noop}
    {...overrides}
  />);
}

describe("agent chat intake entry point", () => {
  it("offers Intake in the live chat and keeps private details closed until opened", () => {
    const html = renderChat();
    expect(html).toContain('data-agent-chat-toggle-intake="true"');
    expect(html).not.toContain('data-coordinator-intake-panel="true"');
    expect(html).not.toContain(makeIntakeJob().intake_brief?.summary);
  });

  it("hides Intake when chat cannot submit to the active project", () => {
    expect(renderChat({ enabled: false })).not.toContain("data-agent-chat-toggle-intake");
    expect(renderChat({ onEnqueueIntake: undefined })).not.toContain("data-agent-chat-toggle-intake");
  });
});
