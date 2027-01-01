export function run() {
    function nested() { missingInside(); }
    nested();
    missingHere();
}

export function ready() {}
export function other() { missingElsewhere(); }
