import type { Metadata } from "next";
import "./globals.css";
export const metadata: Metadata = {
  title: "Ant Queen · LLM Gateway",
  description: "Manage models, access and complete request history.",
};
export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
