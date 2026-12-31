function parse(value: string): string;
function parse(value: number): number;
function parse(value: string | number) {
    return value;
}

export { parse as read };
