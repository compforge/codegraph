class Base:
    def run(self):
        pass


class Child(Base):
    def run(self):
        pass

    def entry(self):
        self.run()
