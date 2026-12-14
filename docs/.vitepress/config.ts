import { defineConfig } from 'vitepress'

const repo = 'https://github.com/hann0w0/SingBox-Panel'

export default defineConfig({
  title: 'SingBox Panel',
  lang: 'zh-CN',
  description: 'SingBox Panel 安装与使用指南',
  srcExclude: ['diagrams/**'],
  head: [['link', { rel: 'icon', href: '/logo.svg' }]],
  themeConfig: {
    logo: { light: '/logo.svg', dark: '/logo-dark.svg' },
    nav: [
      { text: '快速开始', link: '/install' },
      { text: '更新日志', link: `${repo}/releases` },
      { text: '问题反馈', link: `${repo}/issues` }
    ],
    socialLinks: [{ icon: 'github', link: repo }],
    sidebar: [
      { text: '介绍', link: '/' },
      { text: '快速开始', collapsed: false, items: [
        { text: '原生安装', link: '/install' },
        { text: 'Docker 部署', link: '/docker' },
        { text: '接入节点', link: '/install#接入节点' }
      ] },
      { text: '配置管理', collapsed: false, items: [
        { text: '导入配置与面板编辑', link: '/config-overlays' },
        { text: '扩展表单', link: '/config-overlays#扩展表单' }
      ] },
      { text: '部署与维护', collapsed: false, items: [
        { text: 'HTTPS 与反向代理', link: '/docker#https-与-websocket-反向代理' },
        { text: '数据与备份', link: '/docker#数据与备份' },
        { text: '更新与回退', link: '/docker#更新与回退' },
        { text: '从原生面板迁移', link: '/docker#从原生面板迁移' },
        { text: '停止与卸载', link: '/docker#停止与卸载' }
      ] }
    ],
    outline: { label: '本页导航' },
    sidebarMenuLabel: '目录',
    returnToTopLabel: '返回顶部',
    docFooter: { prev: '上一页', next: '下一页' },
    search: { provider: 'local', options: { translations: {
      button: { buttonText: '搜索文档', buttonAriaLabel: '搜索文档' },
      modal: { noResultsText: '没有找到相关内容', resetButtonTitle: '清空搜索',
        footer: { selectText: '选择', navigateText: '切换', closeText: '关闭' } }
    } } }
  }
})
