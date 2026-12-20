import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import mermaid from 'astro-mermaid';
import { unified } from '@astrojs/markdown-remark';
import rehypeMdLinks from './src/rehype-md-links.mjs';

export default defineConfig({
  site: 'https://lodev.namhoainguyen.com',
  // Pages moved in the docs restructure: old links keep working.
  redirects: {
    '/features/commands/': '/usage/commands/',
    '/features/performance/': '/usage/performance/',
    '/features/ports/': '/usage/ports/',
    '/features/varnish/': '/usage/varnish/',
    '/features/nextjs/': '/usage/nextjs/',
    '/features/phpstorm/': '/usage/phpstorm/',
    '/features/health-checks/': '/usage/health-checks/',
    '/features/cron-daemons/': '/configuration/cron-daemons/',
    '/services/shared/': '/configuration/shared-services/',
    '/services/extra/': '/extending/extra-services/',
    '/features/hooks/': '/extending/hooks/',
    '/services/web-image/': '/extending/custom-project/',
    '/features/custom-commands/': '/extending/custom-commands/',
    '/features/repo-commands/': '/extending/repo-commands/',
  },
  markdown: {
    processor: unified({ rehypePlugins: [[rehypeMdLinks, { base: '' }]] }),
  },
  integrations: [
    // Before starlight, so its markdown sees the mermaid code blocks first.
    mermaid(),
    starlight({
      title: 'lodev',
      logo: { src: './public/lodev-logo.svg', replacesTitle: true },
      favicon: '/lodev-mark.svg',
      social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/namnh198/lodev' }],
      sidebar: [
        { label: 'Getting started', items: [{ autogenerate: { directory: 'getting-started' } }] },
        { label: 'Usage', items: [{ autogenerate: { directory: 'usage' } }] },
        { label: 'Configuration', items: [{ autogenerate: { directory: 'configuration' } }] },
        { label: 'Extending', items: [{ autogenerate: { directory: 'extending' } }] },
      ],
      editLink: { baseUrl: 'https://github.com/namnh198/lodev/edit/main/docs/' },
    }),
  ],
});
