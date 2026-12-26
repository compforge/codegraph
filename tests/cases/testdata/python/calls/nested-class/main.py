class Base:
    def run(self):
        pass


class Outer:
    class Child(Base):
        def entry(self):
            self.run()
