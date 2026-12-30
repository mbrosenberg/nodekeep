/** What an app gets for its single sign-on. Only Nodekeep knows the values. */
export const signOnVariables = ['OIDC_ISSUER', 'OIDC_CLIENT_ID', 'OIDC_CLIENT_SECRET']

/** The callbacks in a text with one on each line. */
export const callbacksIn = (text: string) => [...new Set(text.split('\n').map((line) => line.trim()))].filter((line) => line !== '')
