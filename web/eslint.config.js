import js from '@eslint/js'
import reactHooks from 'eslint-plugin-react-hooks'
import { reactRefresh } from 'eslint-plugin-react-refresh'
import { defineConfig, globalIgnores } from 'eslint/config'
import tseslint from 'typescript-eslint'

export default defineConfig([
  globalIgnores(['dist', 'src/gen']),
  js.configs.recommended,
  {
    files: ['**/*.{ts,tsx}'],
    extends: [
      tseslint.configs.strict,
      reactHooks.configs.flat.recommended,
      reactRefresh.configs.vite(),
    ],
  },
  {
    // Buttons and their words come from src/ui/action.tsx, so that each action has one
    // name and one look.
    files: ['src/pages/**/*.tsx'],
    rules: {
      'no-restricted-syntax': ['error', { selector: "JSXOpeningElement[name.name='button']", message: 'Use Button from ui/action.' }],
    },
  },
])
