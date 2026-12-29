// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  site: 'https://odrin.github.io',
  base: '/rhizome-mcp',
  trailingSlash: 'always',
  integrations: [
    starlight({
      title: 'rhizome-mcp',
      description:
        'Crash-safe local task coordination for autonomous AI coding agents over MCP, backed by SQLite.',
      favicon: '/favicon/favicon.ico',
      head: [
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/png',
            href: '/rhizome-mcp/favicon/favicon-96x96.png',
            sizes: '96x96',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/svg+xml',
            href: '/rhizome-mcp/favicon/favicon.svg',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'apple-touch-icon',
            sizes: '180x180',
            href: '/rhizome-mcp/favicon/apple-touch-icon.png',
          },
        },
        {
          tag: 'meta',
          attrs: {
            name: 'apple-mobile-web-app-title',
            content: 'Rhizome MCP',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'manifest',
            href: '/rhizome-mcp/favicon/site.webmanifest',
          },
        },
      ],
      components: {
        Head: './src/components/Head.astro',
      },
      customCss: ['./src/styles/custom.css'],
      editLink: {
        baseUrl: 'https://github.com/Odrin/rhizome-mcp/edit/main/site/',
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/Odrin/rhizome-mcp',
        },
      ],
      sidebar: [
        { label: 'Overview', slug: '' },
        {
          label: 'Guides',
          items: [
            { label: 'Quick start', slug: 'quick-start' },
            { label: 'Status board', slug: 'board' },
            { label: 'Workflow guide', slug: 'workflow' },
            { label: 'Project routing', slug: 'project-routing' },
          ],
        },
        {
          label: 'Architecture & Comparison',
          items: [
            { label: 'Why coding agents need leases', slug: 'why-agents-need-leases' },
            { label: 'How rhizome-mcp compares', slug: 'compare' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { label: 'CLI reference', slug: 'cli' },
            {
              label: 'Canonical specification (GitHub)',
              link: 'https://github.com/Odrin/rhizome-mcp/blob/main/SPEC.md',
              attrs: { target: '_blank', rel: 'noopener' },
            },
          ],
        },
      ],
    }),
  ],
});
