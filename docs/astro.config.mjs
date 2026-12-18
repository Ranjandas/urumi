import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  site: 'https://ranjandas.github.io',
  base: '/urumi',
  // Old page addresses from the first version of the site.
  redirects: {
    '/guide/installation': '/urumi/get-started/install/',
    '/guide/exam-library': '/urumi/take-exams/profiles-and-checks/',
    '/guide/packs': '/urumi/take-exams/add-exams/',
    '/guide/workbench': '/urumi/take-exams/workbench/',
    '/guide/reports': '/urumi/take-exams/score-report/',
    '/guide/cli': '/urumi/reference/cli/',
    '/guide/troubleshooting': '/urumi/help/troubleshooting/',
    '/authoring/schema': '/urumi/reference/exam-yaml/',
    '/authoring/grading': '/urumi/write-exams/checks/',
    '/authoring/agent-skill': '/urumi/write-exams/authoring-skill/',
    '/drivers/overview': '/urumi/extend/drivers/',
    '/drivers/plugins': '/urumi/extend/plugins/',
    '/reference/versioning': '/urumi/reference/versions/',
    '/reference/changelog': '/urumi/help/release-notes/',
  },
  integrations: [
    starlight({
      title: 'Urumi',
      description: 'Practise hands-on exams on your own machine. Urumi builds a lab, times you and checks your work.',
      components: {
        SiteTitle: './src/components/SiteTitle.astro',
        Hero: './src/components/Hero.astro',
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
            { label: 'Take your first practice exam', slug: 'get-started/first-exam' },
          ],
        },
        {
          label: 'Take exams',
          items: [
            { label: 'Add exams', slug: 'take-exams/add-exams' },
            { label: 'Profiles and machine checks', slug: 'take-exams/profiles-and-checks' },
            { label: 'Exam mode and practice mode', slug: 'take-exams/modes' },
            { label: 'Use the workbench', slug: 'take-exams/workbench' },
            { label: 'Read your score report', slug: 'take-exams/score-report' },
          ],
        },
        {
          label: 'Write exams',
          items: [
            { label: 'Write your first exam pack', slug: 'write-exams/first-pack' },
            { label: 'How exam packs work', slug: 'write-exams/how-packs-work' },
            { label: 'Write questions', slug: 'write-exams/questions' },
            { label: 'Build the lab', slug: 'write-exams/lab' },
            { label: 'Write checks', slug: 'write-exams/checks' },
            { label: 'Test your pack', slug: 'write-exams/test' },
            { label: 'Share your pack', slug: 'write-exams/share' },
            { label: 'Write packs with an AI agent', slug: 'write-exams/authoring-skill' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { label: 'exam.yaml', slug: 'reference/exam-yaml' },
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
