class A:
    def run(self):
        pass


class B:
    def run(self):
        pass


class Child(A, B):
    def entry(self):
        self.run()
