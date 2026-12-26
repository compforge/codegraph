class Base:
    def run(self):
        pass


class A(Base):
    pass


class B(Base):
    pass


class Child(A, B):
    def entry(self):
        self.run()
