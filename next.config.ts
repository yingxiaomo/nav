import type { NextConfig } from "next";

const isExportMode = process.env.DOCKER_BUILD !== "true" && !process.env.VERCEL;
const isProduction = process.env.NODE_ENV === "production";
const basePath = process.env.NEXT_PUBLIC_BASE_PATH || "";

const nextConfig: NextConfig = {
  basePath,
  env: { NEXT_PUBLIC_BASE_PATH: basePath },
  output: process.env.DOCKER_BUILD === "true" 
    ? "standalone" 
    : (process.env.VERCEL ? undefined : "export"),
    
  compress: true,
  images: {
    unoptimized: true,
  },
  
  // Performance optimizations
  experimental: {
    optimizeCss: true,
    optimizePackageImports: [
      "lucide-react",
      "@radix-ui/react-*",
      "@dnd-kit/*",
      "framer-motion",
      "zustand"
    ],
  },
  
  // Build optimization
  productionBrowserSourceMaps: false,
  
  // 静态资源优化
  generateBuildId: async () => {
    // 使用时间戳作为默认构建ID，确保每次部署生成不同的缓存键
    return process.env.BUILD_ID || `build-${Date.now().toString(36)}`;
  },
  
  // Turbopack configuration
  turbopack: {},
  
  // 开发环境：将 API 和上传资源代理到后端，避免浏览器跨域问题
  ...(process.env.NODE_ENV !== "production" && !process.env.VERCEL && !process.env.DOCKER_BUILD ? {
    async rewrites() {
      return [
        {
          source: '/api/:path*',
          destination: 'http://localhost:8642/api/:path*',
        },
        {
          source: '/uploads/:path*',
          destination: 'http://localhost:8642/uploads/:path*',
        },
      ];
    },
  } : {}),

  // 添加内容安全策略 (CSP) 和 CDN缓存策略 - 仅在非export模式下生效
  ...(!isExportMode && {
    headers: async () => [
      {
        source: "/_next/static/(.*)",
        headers: [
          {
            key: 'Cache-Control',
            value: 'public, max-age=31536000, immutable',
          },
        ],
      },
      {
        source: "/icon/(.*)",
        headers: [
          {
            key: 'Cache-Control',
            value: 'public, max-age=86400',
          },
        ],
      },
      {
        source: "/(.*)",
        headers: [
          {
            key: "Content-Security-Policy",
            value: [
              // 'unsafe-inline' 是 Next.js hydration 和 PWA 注册所必需的
              // TODO: 未来可考虑迁移到 nonce-based CSP 以增强安全性
              "default-src 'self'",
              `script-src 'self' 'unsafe-inline'${!isProduction ? " 'unsafe-eval'" : ""} https://fonts.googleapis.com https://api.github.com https://*.vercel.com https://cdnjs.cloudflare.com https://static.cloudflareinsights.com`,
              "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com https://cdnjs.cloudflare.com",
              // img-src: 放开 HTTPS 来源以支持外部 favicon
              "img-src 'self' data: https://* http://*",
              "font-src 'self' https://fonts.gstatic.com https://cdnjs.cloudflare.com",
              // connect-src 需允许用户自配的同步端点（S3/R2/MinIO/WebDAV 主机无法预先枚举）。
              // 自托管场景下用户自控所配置的目标，故放行任意 https/http 端点；
              // 命名来源保留以作文档。若要收紧，可改回仅列出实际使用的域名。
              "connect-src 'self' https: http: https://api.github.com https://*.githubusercontent.com https://api.dropboxapi.com https://www.googleapis.com https://iconapi.396638.xyz",
              "form-action 'self'",
              "frame-src 'self'"
            ].join(";")
          },
        ],
      },
      {
        source: '/api/(.*)',
        headers: [
          {
            key: 'Cache-Control',
            value: 'no-store, must-revalidate',
          },
        ],
      },
    ],
  }),
};

export default nextConfig;
