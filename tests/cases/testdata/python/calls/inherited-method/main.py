class Base:
    def run(self):
        pass


class Mid(Base):
    pass


class Child(Mid):
    def entry(self):
        self.run()
