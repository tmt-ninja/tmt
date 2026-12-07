import { createContext } from 'react';

/**
 * App-local presentation only; conversation, draft and admission owners stay with callers. Chat
 * names itself, and a thread's window names itself a `discussion`, the Comments drawer's look,
 * wherever it is shown. Outside both there is no conversation: a part draws its plain form.
 */
export const ConversationPresentation = createContext<'chat' | 'discussion' | undefined>(undefined);
