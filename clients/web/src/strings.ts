// Every user-visible string, in one place so translations can be added later (Q-43).
export const strings = {
  appName: 'litecom',
  serverVersion: (v: string) => `Server ${v}`,
  serverUnreachable: 'The server cannot be reached.',
} as const
