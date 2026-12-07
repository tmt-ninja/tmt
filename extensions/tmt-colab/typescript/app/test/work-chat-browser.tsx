import { createRoot, type Root } from 'react-dom/client';
import { useWorkChat } from '../src/work-chat.js';
import type { PageTransport } from '../src/transport.js';

/** What the Work page's second binding did (#7314): opened, subscribed and closed. */
export const events: string[] = [];

/** A transport whose Work page opens once, can write (or not), and records its lifecycle. */
function transport(writable: boolean): PageTransport {
  return {
    page: async (id: string) => {
      events.push(`open:${id}`);
      return {
        id,
        title: 'GUI squad',
        binding: {
          ...(writable ? { discussion: { deviceId: 'device' } } : {}),
          subscribe(publish: (view: unknown) => void) {
            events.push('subscribe');
            publish({ title: 'GUI squad', threads: [], asks: [] });
            return () => events.push('unsubscribe');
          },
          close: () => events.push('close'),
        },
      };
    },
  } as unknown as PageTransport;
}

function Probe({ source, workPage }: { source: PageTransport; workPage?: string }) {
  const chat = useWorkChat(source, workPage);
  return <output data-state={chat?.state ?? 'none'}>{chat?.state ?? 'none'}</output>;
}

let root: Root | undefined;
/** Renders the hook for `workPage`, or with none; `unmount` leaves the route. */
export function mountWorkChat(workPage: string | undefined, writable = true) {
  const host = document.getElementById('work-chat') ?? document.createElement('main');
  host.id = 'work-chat';
  document.body.append(host);
  root ??= createRoot(host);
  root.render(<Probe source={source(writable)} workPage={workPage} />);
}
const sources = new Map<boolean, PageTransport>();
const source = (writable: boolean) => {
  if (!sources.has(writable)) sources.set(writable, transport(writable));
  return sources.get(writable)!;
};
export function unmountWorkChat() {
  root?.unmount();
  root = undefined;
}
