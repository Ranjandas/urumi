import { defineCollection, z } from 'astro:content';
import { docsLoader } from '@astrojs/starlight/loaders';
import { docsSchema } from '@astrojs/starlight/schema';

export const collections = {
  docs: defineCollection({
    loader: docsLoader(),
    // eyebrow: a short line above the home page's title.
    schema: docsSchema({ extend: z.object({ eyebrow: z.string().optional() }) }),
  }),
};
