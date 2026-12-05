import type { ReactNode } from "react";
import { MeetScreen } from "../chapter-scenes/MeetScreen";
import { useStrings } from "../lang/useStrings";

// The four scenes of the start journey. Each is one complete picture; the
// journey adds a layer to the same foundation at every step.

const mini =
  "min-w-0 overflow-hidden border border-term-edge bg-term p-3 font-mono text-[12.5px] leading-[1.55] text-t-text";

function Pane({
  name,
  driver,
  tone,
  children,
}: {
  name: string;
  driver: string;
  tone: string;
  children: ReactNode;
}) {
  return (
    <div className={mini}>
      <div className="mb-1.5 flex justify-between text-t-muted">
        <b className="text-t-text">{name}</b>
        <span className={tone}>{driver}</span>
      </div>
      {children}
    </div>
  );
}

const Arrow = ({ children }: { children: ReactNode }) => (
  <div className="col-span-full text-center font-mono text-xs font-semibold text-muted">
    {children}
  </div>
);

const New = ({ children }: { children: ReactNode }) => (
  <span className="ml-1.5 bg-t-accent px-1.5 py-0.5 text-[10px] font-semibold text-term-bar">
    {children}
  </span>
);

export function TalkScene() {
  const { scenes } = useStrings().journey;
  return (
    <div className="grid grid-cols-1 content-center gap-3 sm:grid-cols-2">
      <Pane name="lead" driver="claude" tone="text-t-review">
        <span className="text-t-accent">$ </span>tmt talk builder "add a login test"
        <br />
        <br />
        <span className="text-t-working">✓</span> Completed request req_9ba4… for builder (%7)
        <br />
        Test added, 12 passed
      </Pane>
      <Pane name="builder" driver="codex" tone="text-t-link">
        <span className="text-t-dim">{'<tmt-reply from="lead">'}</span>
        <br />
        add a login test
        <br />
        <span className="text-t-dim">…working…</span>
        <br />
        <span className="text-t-accent">$ </span>tmt reply req_9ba4… --receipt v2_… --message "Test
        added, 12 passed"
        <br />
        <span className="text-t-working">✓</span> Submitted response for request req_9ba4…
      </Pane>
      <Arrow>{scenes.talkArrow}</Arrow>
    </div>
  );
}

export function BoardStepScene() {
  const { scenes } = useStrings().journey;
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
      <div className={mini}>
        <div className="mb-1.5 flex justify-between text-t-muted">
          <b className="text-t-text">tmt ops ui</b>
          <New>{scenes.boardNew}</New>
        </div>
        <pre className="m-0 font-mono text-[12.5px] leading-[1.55] whitespace-pre-wrap">
          <span className="text-t-working">●</span>
          {" builder   "}
          <span className="text-t-working">working</span>
          {"  login test\n"}
          <span className="text-t-waiting">◆</span>
          {" reviewer  review   #412\n"}
          <span className="text-t-working">●</span>
          {" tester    "}
          <span className="text-t-working">working</span>
          {"  e2e\n"}
          <span className="text-t-dim">○ docs idle –</span>
        </pre>
      </div>
      <div className="grid content-start gap-3">
        <Pane name="lead" driver="claude" tone="text-t-review">
          <span className="text-t-waiting">[tmt] reply from builder</span>
        </Pane>
        <Pane name="builder" driver="codex" tone="text-t-link">
          <span className="text-t-working">✓ </span>test added
        </Pane>
        <Arrow>{scenes.boardArrow}</Arrow>
      </div>
    </div>
  );
}

function Machine({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="min-w-0 overflow-hidden border border-term-edge bg-term font-mono text-xs leading-[1.55] text-t-text">
      <div className="flex justify-between bg-term-bar px-2.5 py-1.5 font-semibold text-t-muted">
        <span>{name}</span>
        <span className="text-t-working">●</span>
      </div>
      <div className="p-2.5">{children}</div>
    </div>
  );
}

export function ColabScene() {
  const { scenes } = useStrings().journey;
  return (
    <div className="grid grid-cols-1 gap-3">
      <Machine name={scenes.yourLaptop}>
        <span className="text-t-working">●</span> lead
        <br />
        <span className="text-t-working">●</span> builder
        <br />
        <span className="text-t-waiting">◆</span> reviewer
        <br />
        <span className="text-t-working">●</span> tester
      </Machine>
      <div className="col-span-full text-center font-mono text-[11px] font-semibold text-muted">
        ⇣ {scenes.sharedPage} <New>{scenes.inProgress}</New>
      </div>
      <div className="col-span-full overflow-hidden border border-rule bg-sheet text-text">
        <div className="flex items-center gap-1.5 bg-rule px-2.5 py-1.5 font-mono text-[11px] text-muted">
          <i className="size-2 bg-dim" />
          <i className="size-2 bg-dim" />
          <i className="size-2 bg-dim" />
          <span className="ml-1.5">{scenes.pageTitle}</span>
        </div>
        <div className="grid grid-cols-1 gap-3 p-3 text-[13px] leading-normal sm:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          <div>
            <h5 className="m-0 mb-1 font-body text-[15px] font-semibold">{scenes.planHeading}</h5>
            1. {scenes.planOne} <span className="text-working">✓</span>
            <br />
            2. {scenes.planTwo} <span className="text-working">✓</span>
            <br />
            3. {scenes.planThree} <span className="text-waiting">◆ {scenes.decide}</span>
          </div>
          <div className="grid gap-1.5 text-[12.5px]">
            <div className="border-l-[3px] border-rule pl-2">
              <b className="font-mono text-[11px]">reviewer</b>
              <br />
              {scenes.reviewerSays}
            </div>
            <div className="border-l-[3px] border-rule pl-2">
              <b className="font-mono text-[11px]">tester</b>
              <br />
              {scenes.testerSays}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// The planned meeting, drawn as the terminal view of the Meet page: phase 1 is
// terminal-only. The script frame with two raised hands is the one shown.
export function MeetScene() {
  const { scenes } = useStrings().journey;
  return (
    <div className="grid content-center gap-3">
      <MeetScreen index={0} mode="host" />
      <div className="text-center font-mono text-xs font-semibold text-muted">
        {scenes.meetArrow} <New>{scenes.planned}</New>
      </div>
    </div>
  );
}
