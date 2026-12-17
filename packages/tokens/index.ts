export interface Palette {
  id: 'vilakku' | 'kasavu' | 'kanmashi';
  name: string;
  /** The name in Malayalam. */
  nativeName: string;
  description: string;
}

/** The themes in tokens.css. The first one is the default. */
export const palettes: readonly Palette[] = [
  {
    id: 'vilakku',
    name: 'Vilakku',
    nativeName: 'വിളക്ക്',
    description: 'Indigo and brass, like an oil lamp at night',
  },
  {
    id: 'kasavu',
    name: 'Kasavu',
    nativeName: 'കസവ്',
    description: 'Cream and gold, like festival cloth',
  },
  {
    id: 'kanmashi',
    name: 'Kanmashi',
    nativeName: 'കണ്മഷി',
    description: 'Charcoal and brass, like kohl',
  },
];
