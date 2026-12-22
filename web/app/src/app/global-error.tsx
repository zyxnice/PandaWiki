'use client';
import ErrorPng from '@/assets/images/500.png';
import Footer from '@/components/footer';
import { lightTheme } from '@/theme';
import { DEFAULT_SOURCE_CODE_URL } from '@/utils/sourceCodeUrl';
import { Box, Stack } from '@mui/material';
import { ThemeProvider } from '@ctzhian/ui';
import Image from 'next/image';

export default function GlobalError({
  error,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  return (
    <html lang='en'>
      <body>
        <ThemeProvider theme={lightTheme}>
          <Box
            sx={{
              position: 'relative',
              pt: 28,
              minHeight: '100vh',
              // room for the fixed footer below (about 65px)
              pb: 12,
            }}
          >
            <Stack
              sx={{
                maxWidth: 1200,
                overflow: 'auto',
                pb: 6,
                mx: 'auto',
              }}
              justifyContent='center'
              alignItems='center'
            >
              <Image
                src={ErrorPng}
                unoptimized
                alt='404'
                width={380}
                height={200}
              />
              <Stack
                gap={3}
                alignItems='center'
                sx={{ color: 'text.tertiary', fontSize: 14, mt: 3 }}
              >
                页面出错了 {error.digest}
              </Stack>
            </Stack>

            <Box
              sx={{
                // the footer is taller than 40px; a fixed height cut off its last row
                minHeight: 40,
                position: 'fixed',
                bottom: 0,
                left: 0,
                right: 0,
                zIndex: 1000,
              }}
            >
              {/* replaces the root layout, so no store and no SOURCE_CODE_URL here */}
              <Footer
                showBrand={false}
                sourceCodeUrl={DEFAULT_SOURCE_CODE_URL}
              />
            </Box>
          </Box>
        </ThemeProvider>
      </body>
    </html>
  );
}
