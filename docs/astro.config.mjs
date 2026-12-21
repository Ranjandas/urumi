import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  site: 'https://urumi.dev',
  // Old page addresses from the first version of the site.
  redirects: {
    '/guide/installation': '/get-started/install/',
    '/guide/exam-library': '/take-scenarios/profiles-and-checks/',
    '/guide/packs': '/take-scenarios/add-packs/',
    '/guide/workbench': '/take-scenarios/workbench/',
    '/guide/reports': '/take-scenarios/score-report/',
    '/guide/cli': '/reference/cli/',
    '/guide/troubleshooting': '/help/troubleshooting/',
    '/authoring/schema': '/reference/urumi-yaml/',
    '/authoring/grading': '/write-packs/checks/',
    '/authoring/agent-skill': '/write-packs/authoring-skill/',
    '/drivers/overview': '/extend/drivers/',
    '/drivers/plugins': '/extend/plugins/',
    '/reference/versioning': '/reference/versions/',
    '/reference/changelog': '/help/release-notes/',
    // Pages that moved when exams became scenarios and packs (0.1.0).
    '/get-started/first-exam': '/get-started/first-scenario/',
    '/take-exams/add-exams': '/take-scenarios/add-packs/',
    '/take-exams/profiles-and-checks': '/take-scenarios/profiles-and-checks/',
    '/take-exams/modes': '/take-scenarios/modes/',
    '/take-exams/workbench': '/take-scenarios/workbench/',
    '/take-exams/score-report': '/take-scenarios/score-report/',
    '/write-exams/first-pack': '/write-packs/first-pack/',
    '/write-exams/how-packs-work': '/write-packs/how-packs-work/',
    '/write-exams/questions': '/write-packs/questions/',
    '/write-exams/lab': '/write-packs/lab/',
    '/write-exams/checks': '/write-packs/checks/',
    '/write-exams/test': '/write-packs/test/',
    '/write-exams/share': '/write-packs/share/',
    '/write-exams/authoring-skill': '/write-packs/authoring-skill/',
    '/reference/exam-yaml': '/reference/urumi-yaml/',
  },
  integrations: [
    starlight({
      title: 'Urumi',
      description: 'Real labs. Real problems. Checked automatically. Urumi builds a hands-on lab on your computer, starts the clock and checks your work.',
      // The image link previews show (1280 x 640).
      head: [
        { tag: 'meta', attrs: { property: 'og:image', content: 'https://urumi.dev/og/urumi.png' } },
        { tag: 'meta', attrs: { property: 'og:image:width', content: '1280' } },
        { tag: 'meta', attrs: { property: 'og:image:height', content: '640' } },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:alt',
            content: 'Urumi: Practice is your edge. A Kubernetes scenario in the Urumi workbench, with its practice check passed.',
          },
        },
        { tag: 'meta', attrs: { name: 'twitter:image', content: 'https://urumi.dev/og/urumi.png' } },
      ],
      components: {
        SiteTitle: './src/components/SiteTitle.astro',
        Hero: './src/components/Hero.astro',
        Banner: './src/components/Banner.astro',
      },
      expressiveCode: {
        // Code blocks look like the app's terminal in both themes.
        themes: ['github-dark-default'],
        useStarlightUiThemeColors: false,
        styleOverrides: {
          borderRadius: '0.375rem',
          borderColor: 'var(--tline)',
          codeBackground: 'var(--term)',
          codeForeground: 'var(--tink)',
          codeFontFamily: "'JetBrains Mono', ui-monospace, Menlo, Consolas, monospace",
          uiFontFamily: "'Funnel Sans', system-ui, sans-serif",
          frames: {
            shadowColor: 'transparent',
            editorTabBarBackground: 'var(--tbar)',
            editorActiveTabBackground: 'var(--term)',
            editorActiveTabForeground: 'var(--tink)',
            editorTabBarBorderBottomColor: 'var(--tline)',
            terminalBackground: 'var(--term)',
            terminalTitlebarBackground: 'var(--tbar)',
            terminalTitlebarForeground: 'var(--tdim)',
            terminalTitlebarBorderBottomColor: 'var(--tline)',
            inlineButtonForeground: 'var(--tink)',
            inlineButtonBorder: 'var(--tline)',
          },
        },
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/Ranjandas/urumi',
        },
      ],
      customCss: [
        '@urumi/tokens/tokens.css',
        '@urumi/tokens/fonts.css',
        './src/styles/urumi-docs.css',
      ],
      sidebar: [
        { label: 'Overview', slug: 'docs' },
        {
          label: 'Get started',
          items: [
            { label: 'Install Urumi', slug: 'get-started/install' },
            { label: 'Try your first scenario', slug: 'get-started/first-scenario' },
          ],
        },
        {
          label: 'Take scenarios',
          items: [
            { label: 'Add packs', slug: 'take-scenarios/add-packs' },
            { label: 'Profiles and machine checks', slug: 'take-scenarios/profiles-and-checks' },
            { label: 'Practice and strict mode', slug: 'take-scenarios/modes' },
            { label: 'Use the workbench', slug: 'take-scenarios/workbench' },
            { label: 'Keys the browser keeps', slug: 'take-scenarios/browser-keys' },
            { label: 'Read your score report', slug: 'take-scenarios/score-report' },
          ],
        },
        {
          label: 'Write packs',
          items: [
            { label: 'Write your first pack', slug: 'write-packs/first-pack' },
            { label: 'How Urumi fits together', slug: 'write-packs/concepts' },
            { label: 'How packs work', slug: 'write-packs/how-packs-work' },
            { label: 'Write questions', slug: 'write-packs/questions' },
            { label: 'Build the lab', slug: 'write-packs/lab' },
            { label: 'Write checks', slug: 'write-packs/checks' },
            { label: 'Test your pack', slug: 'write-packs/test' },
            { label: 'Build a collection', slug: 'write-packs/collections' },
            { label: 'Share your pack', slug: 'write-packs/share' },
            { label: 'Content rules', slug: 'write-packs/content-rules' },
            { label: 'Write packs with an AI agent', slug: 'write-packs/authoring-skill' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { label: 'urumi.yaml', slug: 'reference/urumi-yaml' },
            { label: 'Checks', slug: 'reference/checks' },
            { label: 'Template values', slug: 'reference/templates' },
            { label: 'Command line', slug: 'reference/cli' },
            { label: 'Versions and compatibility', slug: 'reference/versions' },
          ],
        },
        {
          label: 'Extend Urumi',
          items: [
            { label: 'Drivers', slug: 'extend/drivers' },
            { label: 'Driver plugins', slug: 'extend/plugins' },
          ],
        },
        {
          label: 'Help',
          items: [
            { label: 'Troubleshooting', slug: 'help/troubleshooting' },
            { label: 'Known issues', slug: 'help/known-issues' },
            { label: 'Release notes', slug: 'help/release-notes' },
          ],
        },
        { label: 'Security', slug: 'security' },
        { label: 'The story behind Urumi', slug: 'story' },
      ],
    }),
  ],
});
