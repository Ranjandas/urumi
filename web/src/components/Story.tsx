import { useEffect, useRef } from 'react';
import { mountStory, storyHtml } from '@urumi/story';
import '@urumi/story/story.css';

// Made once, because React writes the HTML again when this object changes, and that would stop the drawings.
const html = { __html: storyHtml };

export default function Story() {
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => mountStory(root.current!), []);
  return <div ref={root} dangerouslySetInnerHTML={html} />;
}
